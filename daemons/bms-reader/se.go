package main

// SE — PACE RS485 mode 04 (Schneider Electric, не SolarEdge).
// 19200 8N1, Modbus RTU, slave 1, input registers (0x04).
// Карта снята живым опросом PACE; публичной RS485-спецификации нет.
// В протоколе подтверждены pack U/I, SOC/SOH, ёмкость, 2 температуры,
// max/min ячейки и ASCII SN. Полного массива ячеек протокол не отдаёт.

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type seBMS struct{}

func (seBMS) TypeID() uint8      { return typeSE }
func (seBMS) Name() string       { return "SCHNEIDER-ELECTRIC" }
func (seBMS) Framing() uint8     { return framingMRTU }
func (seBMS) Speeds() []int      { return []int{19200} }
func (seBMS) SupportsTCP() bool  { return false }
func (seBMS) MissThreshold() int { return 3 }
func (seBMS) MaxAddr() int       { return 1 }
func (seBMS) MinAddr() int       { return 1 }

const seQty = 32

func seReadBlock(t Transport, addr int, to time.Duration) ([]uint16, error) {
	return modbusReadBlockFn(t, addr, modbusFnReadInput, 0, seQty, to)
}

func sePlausible(v []uint16) bool {
	if len(v) < seQty {
		return false
	}
	volt := int(v[10])
	cur := int(int16(v[12]))
	soc := int(v[14])
	soh := int(v[20])
	cap := int(v[21])
	maxCell := int(v[24])
	minCell := int(v[25])
	return volt >= 1000 && volt <= 6000 &&
		cur > -10000 && cur < 10000 &&
		soc >= 0 && soc <= 1000 &&
		soh >= 0 && soh <= 100 &&
		cap >= 1 && cap <= 10000 &&
		maxCell >= 1000 && maxCell <= 4500 &&
		minCell >= 1000 && minCell <= 4500 &&
		maxCell >= minCell
}

func seBase(t Transport, adr int, sn string) string {
	if sn != "" {
		return sanitizeBase(sn)
	}
	return fmt.Sprintf("SCHNEIDER-ELECTRIC-%s-%d", sourceName(t), adr)
}

func seSerial(t Transport) string {
	v, err := modbusReadBlockFn(t, 1, modbusFnReadInput, 0x20, 13, 250*time.Millisecond)
	if err != nil {
		return ""
	}
	// В SE ASCII лежит в младшем байте каждого регистра (0x0033, 0x0032...).
	b := make([]byte, 0, len(v))
	for _, x := range v {
		b = append(b, byte(x))
	}
	s := strings.TrimSpace(strings.Trim(string(b), "\x00"))
	if len(s) < 4 {
		return ""
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7E {
			return ""
		}
	}
	return s
}

func (seBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if !containsAddr(candidates, 1) {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	v, err := seReadBlock(t, 1, 250*time.Millisecond)
	if err != nil {
		if err == errGrowattException {
			return probeResult{Kind: probeNotMine}, nil
		}
		return probeResult{Kind: probeNoAnswer}, nil
	}
	if !sePlausible(v) {
		return probeResult{Kind: probeNotMine}, nil
	}
	time.Sleep(growattGap) // SE не любит два запроса без межкадровой паузы
	sn := seSerial(t)
	if sn == "" {
		return probeResult{Kind: probeNotMine}, nil
	}
	return probeResult{Kind: probeFound, Slots: []probeSlot{{Addr: 1, Base: seBase(t, 1, sn)}}}, nil
}

func (seBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr != 1 {
		return zero, fmt.Errorf("se: адрес %d, ожидался 1", addr)
	}
	v, err := seReadBlock(t, 1, defTimeout(t))
	if err != nil {
		return zero, err
	}
	if !sePlausible(v) {
		return zero, errGrowattBadData
	}
	var r bmscontract.Telemetry
	// В SE-протоколе есть только max/min ячейки. По требованию оператора
	// синтезируем 16-ячеечный массив: max → ячейка 1, min → ячейка 2,
	// остаток напряжения пака распределяем поровну на 3..16.
	r.CellCount = 16
	maxMV := int(v[24])
	minMV := int(v[25])
	totalMV := int(v[10]) * 10 // 0.01 V -> mV
	if maxMV > 0 && minMV > 0 && maxMV >= minMV && totalMV > maxMV+minMV {
		r.CellsMV[0] = uint16(maxMV)
		r.CellsMV[1] = uint16(minMV)
		rem := totalMV - maxMV - minMV
		per := rem / 14
		extra := rem % 14
		for i := 2; i < 16; i++ {
			r.CellsMV[i] = uint16(per)
			if i-2 < extra {
				r.CellsMV[i]++
			}
		}
	} else {
		// Нет max/min — равномерно по пакету, чтобы не публиковать нули.
		per := totalMV / 16
		for i := 0; i < 16; i++ {
			r.CellsMV[i] = uint16(per)
		}
	}
	validTemps := 0
	for _, raw := range []uint16{v[22], v[23]} {
		c := int16(raw)
		if c < -400 || c > 1000 {
			continue
		}
		r.TempsDC[validTemps] = c
		validTemps++
	}
	r.TempCount = uint8(validTemps)
	r.CurrentDA = -int32(int16(v[12])) // BMS: заряд +; контракт: разряд +
	r.TotalCV = v[10]
	r.PortCV = v[10]
	r.SocDP = v[14]
	r.SohDP = v[20] * 10
	r.CapMAh = uint32(v[21]) * 100
	r.RatedMAh = 0 // design capacity протокол SE не отдаёт
	r.Mode = modeFromCurrent(r.CurrentDA)
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	return r, nil
}
