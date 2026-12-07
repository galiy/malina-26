package main

// PACE-MODBUS — RS485 Modbus RTU, 9600, slave 1..15.
// ТЗ: review/pace-p16s200a/tz-combined-20261207.md §7.

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type paceModbusBMS struct{}

func (paceModbusBMS) TypeID() uint8  { return typePaceModbus }
func (paceModbusBMS) Name() string   { return "PACE-MODBUS" }
func (paceModbusBMS) Framing() uint8 { return framingMRTU }
func (paceModbusBMS) Speeds() []int  { return []int{9600} }

func (paceModbusBMS) SupportsTCP() bool { return false }

func (paceModbusBMS) MissThreshold() int { return 3 }
func (paceModbusBMS) MaxAddr() int       { return 15 }
func (paceModbusBMS) MinAddr() int       { return 1 }

// paceModbusPause — межкадровая/межзапросная пауза. Без неё второй BMS
// на шине не успевает ответить на 0x0000×32 (проверено на .68).
func paceModbusPause() {
	if growattGap > 0 {
		time.Sleep(growattGap)
	}
}

func (paceModbusBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if len(candidates) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	var slots []probeSlot
	for i, adr := range candidates {
		if adr < 1 || adr > 15 {
			continue
		}
		vals, err := growattReadBlock(t, adr, 0x0000, 32, 200*time.Millisecond) // 200ms
		if err != nil || !paceModbusPlausible(vals) {
			if len(slots) > 0 || i == 0 {
				break
			}
			continue
		}
		temps, terr := growattReadBlock(t, adr, 0x001F, 6, 200*time.Millisecond)
		paceModbusPause()
		if terr != nil || len(temps) < 6 || !paceModbusTempsPlausible(temps) {
			if len(slots) > 0 || i == 0 {
				break
			}
			continue
		}
		base := paceModbusBase(t, adr)
		slots = append(slots, probeSlot{Addr: adr, Base: base})
	}
	if len(slots) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	return probeResult{Kind: probeFound, Slots: slots}, nil
}

func paceModbusPlausible(v []uint16) bool {
	if len(v) < 31 {
		return false
	}
	cur := int16(v[0])
	volt := int(v[1])
	soc := int(v[2])
	soh := int(v[3])
	if cur == -32768 || volt < 1000 || volt > 60000 || soc > 100 || soh > 100 {
		return false
	}
	for i := 0; i < 16; i++ {
		if v[15+i] < 1000 || v[15+i] > 5000 {
			return false
		}
	}
	return true
}

func paceModbusTempsPlausible(v []uint16) bool {
	for _, x := range v {
		t := int16(x)
		if t < -400 || t > 1000 {
			return false
		}
	}
	return true
}

func paceModbusBase(t Transport, adr int) string {
	paceModbusPause()
	vals, err := growattReadBlock(t, adr, 0x00A0, 10, 200*time.Millisecond)
	paceModbusPause()
	if err == nil && len(vals) == 10 {
		b := make([]byte, 0, 20)
		for _, v := range vals {
			b = append(b, byte(v>>8), byte(v))
		}
		s := strings.TrimSpace(strings.Trim(string(b), "\x00"))
		if s != "" {
			return s
		}
	}
	return fmt.Sprintf("PACE-MODBUS-%s-%d", sourceName(t), adr)
}

func (paceModbusBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr < 1 || addr > 15 {
		return zero, fmt.Errorf("pace-modbus: адрес %d", addr)
	}
	paceModbusPause()
	vals, err := growattReadBlock(t, addr, 0x0000, 32, defTimeout(t))
	if err != nil || len(vals) < 32 {
		return zero, fmt.Errorf("pace-modbus: 0x0000: %w", err)
	}
	paceModbusPause()
	temps, err := growattReadBlock(t, addr, 0x001F, 6, defTimeout(t))
	if err != nil || len(temps) < 6 {
		return zero, fmt.Errorf("pace-modbus: 0x001F: %w", err)
	}
	var r bmscontract.Telemetry
	cur := int16(vals[0])
	r.CurrentDA = -int32(cur) // 10 мА, разряд +
	r.TotalCV = vals[1]
	r.PortCV = vals[1]
	r.SocDP = clampU16(uint32(vals[2])*10, 0, 1000)
	r.SohDP = clampU16(uint32(vals[3])*10, 0, 1000)
	r.RemainingMAh = uint32(vals[4]) * 10
	r.CapMAh = uint32(vals[5]) * 10
	r.RatedMAh = uint32(vals[6]) * 10
	r.Cycles = vals[7]
	r.CellCount = 16
	for i := 0; i < 16; i++ {
		r.CellsMV[i] = vals[15+i]
	}
	r.TempCount = 6
	for i := 0; i < 6; i++ {
		r.TempsDC[i] = int16(temps[i])
	}
	// Alarm: 0x0009 Warning, 0x000A Protection, 0x000B Fault, 0x000C Balance.
	setRegAlarm(&r.Alarm, 88, vals[9])
	setRegAlarm(&r.Alarm, 104, vals[10])
	// 0x000B: биты 0..7 — Fault; 8..14 — Status/state (не алармы).
	setRegAlarm(&r.Alarm, 120, vals[11]&0x00FF)
	setRegAlarm(&r.Alarm, 136, vals[12])
	if vals[11]&(1<<10) != 0 {
		r.Flags |= bmscontract.FlagChargeMOS
	}
	if vals[11]&(1<<11) != 0 {
		r.Flags |= bmscontract.FlagDischargeMOS
	}
	r.Mode = modeFromCurrent(r.CurrentDA)
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	paceModbusPause()
	return r, nil
}

func setRegAlarm(a *[bmscontract.AlarmLen]byte, base int, v uint16) {
	for b := 0; b < 16; b++ {
		if v&(1<<uint(b)) != 0 {
			setAlarmBit(a, base+b)
		}
	}
}

func clampU16(v uint32, lo, hi uint16) uint16 {
	if v < uint32(lo) {
		return lo
	}
	if v > uint32(hi) {
		return hi
	}
	return uint16(v)
}
