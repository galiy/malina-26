package main

// PACE-RS232 — сервисный RS232, PACE ASCII VER 0x25, один порт = одна BMS.
// ТЗ: review/pace-p16s200a/tz-pace-rs232-20261207.md.

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type paceRS232BMS struct{}

func (paceRS232BMS) TypeID() uint8  { return typePaceRS232 }
func (paceRS232BMS) Name() string   { return "PACE-RS232" }
func (paceRS232BMS) Framing() uint8 { return framingNative }
func (paceRS232BMS) Speeds() []int  { return []int{9600} }

// PACE-типы — только serial.
func (paceRS232BMS) SupportsTCP() bool { return false }

func (paceRS232BMS) MissThreshold() int { return 3 }
func (paceRS232BMS) MaxAddr() int       { return 1 }
func (paceRS232BMS) MinAddr() int       { return 1 }

var pacePackGap = 100 * time.Millisecond

// paceReq отправляет PACE-кадр и проверяет ADR ответа.
func paceReq(t Transport, ver byte, adr int, cid2 byte, info []byte, to time.Duration) (paceFrame, error) {
	if err := t.Write(buildPaceVer(ver, adr, cid2, info)); err != nil {
		return paceFrame{}, err
	}
	f, err := readPaceTimeout(t, to)
	if err != nil {
		return f, err
	}
	if f.ADR != adr {
		return f, fmt.Errorf("pace: ADR ответа %d != %d", f.ADR, adr)
	}
	return f, nil
}

// paceSN — первые 20 байт ответа 0xC2 (BMS SN), с обрезкой пробелов/NUL.
func paceSN(info []byte) string {
	if len(info) < 20 {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(info[:20]), "\x00"))
}

func (paceRS232BMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if !containsAddr(candidates, 1) {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	// C1 — модель/версия, быстрый отпечаток.
	if _, err := paceReq(t, 0x25, 1, 0xC1, nil, 200*time.Millisecond); err != nil {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	// C2 — SN (BASE), необязателен для опознания.
	base := ""
	if f, err := paceReq(t, 0x25, 1, 0xC2, nil, 200*time.Millisecond); err == nil && f.RTN == 0 {
		base = paceSN(f.Info)
	}
	// 0x42 — правдоподобная телеметрия.
	f, err := paceReq(t, 0x25, 1, 0x42, []byte{0x01}, 200*time.Millisecond)
	if err != nil || f.RTN != 0 {
		return probeResult{Kind: probeNotMine}, nil
	}
	r, err := parsePacePack42(f.Info)
	if err != nil || !pacePackPlausible(r) {
		return probeResult{Kind: probeNotMine}, nil
	}
	if base == "" {
		base = "PACE-RS232-" + sourceName(t)
	}
	return probeResult{Kind: probeFound, Slots: []probeSlot{{Addr: 1, Base: base}}}, nil
}

func pacePackPlausible(r bmscontract.Telemetry) bool {
	if r.CellCount < 1 || r.CellCount > bmscontract.MaxCells {
		return false
	}
	if r.TempCount < 1 || r.TempCount > 8 {
		return false
	}
	for i := 0; i < int(r.CellCount); i++ {
		if r.CellsMV[i] < 1000 || r.CellsMV[i] > 5000 {
			return false
		}
	}
	return true
}

func (paceRS232BMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr != 1 {
		return zero, fmt.Errorf("pace-rs232: адрес %d, ожидался 1", addr)
	}
	f, err := paceReq(t, 0x25, 1, 0x42, []byte{0x01}, defTimeout(t))
	if err != nil || f.RTN != 0 {
		return zero, fmt.Errorf("pace-rs232: 0x42: %w rtn=%d", err, f.RTN)
	}
	r, err := parsePacePack42(f.Info)
	if err != nil {
		return zero, err
	}
	if pacePackGap > 0 {
		time.Sleep(pacePackGap)
	}
	if s, err := paceReq(t, 0x25, 1, 0x44, []byte{0x01}, defTimeout(t)); err == nil && s.RTN == 0 {
		applyPacePack44(&r, s.Info)
	}
	if r.Mode == 0 {
		r.Mode = modeFromCurrent(r.CurrentDA)
	}
	return r, nil
}

// parsePacePack42 разбирает 0x42 PACE-RS232/RS485(AB) в контракт.
func parsePacePack42(p []byte) (bmscontract.Telemetry, error) {
	var r bmscontract.Telemetry
	if len(p) < 4 {
		return r, fmt.Errorf("pace 0x42: коротко %d", len(p))
	}
	n := int(p[2])
	if n < 1 || n > bmscontract.MaxCells {
		return r, fmt.Errorf("pace 0x42: ячеек %d", n)
	}
	r.CellCount = uint8(n)
	o := 3
	cellSum := 0
	for i := 0; i < n; i++ {
		if o+2 > len(p) {
			return r, fmt.Errorf("pace 0x42: нет ячеек")
		}
		r.CellsMV[i] = u16be(p, o)
		cellSum += int(r.CellsMV[i])
		o += 2
	}
	if o >= len(p) {
		return r, fmt.Errorf("pace 0x42: нет temp_count")
	}
	tn := int(p[o])
	o++
	if tn > bmscontract.MaxTemps {
		tn = bmscontract.MaxTemps
	}
	r.TempCount = uint8(tn)
	for i := 0; i < tn; i++ {
		if o+2 > len(p) {
			return r, fmt.Errorf("pace 0x42: нет температур")
		}
		r.TempsDC[i] = int16(u16be(p, o)) - 2731
		o += 2
	}
	if o+13 > len(p) {
		return r, fmt.Errorf("pace 0x42: нет телеметрии")
	}
	r.CurrentDA = -int32(int16(u16be(p, o))) // 10 мА, разряд +
	o += 2
	voltMV := int(u16be(p, o))
	o += 2
	// У PACE-RS232 voltage — мВ. Если поле не похоже на напряжение пака
	// (бывает на кривых прошивках), берём сумму ячеек.
	if voltMV < 1000 || (cellSum > 0 && absInt(voltMV-cellSum) > cellSum/4) {
		voltMV = cellSum
	}
	r.TotalCV = uint16(voltMV / 10)
	r.PortCV = r.TotalCV

	rem := u16be(p, o)
	o += 2
	o++ // custom
	full := u16be(p, o)
	o += 2
	cyc := u16be(p, o)
	o += 2
	design := u16be(p, o)
	r.Cycles = cyc
	r.RemainingMAh = uint32(rem) * 10
	r.CapMAh = uint32(full) * 10
	if design == 0 || design < full {
		design = full
	}
	r.RatedMAh = uint32(design) * 10
	if full > 0 {
		r.SocDP = clampU16(uint32(rem)*1000/uint32(full), 0, 1000)
		if design > 0 {
			r.SohDP = clampU16(uint32(full)*1000/uint32(design), 0, 1000)
		}
	}
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	return r, nil
}

// applyPacePack44 раскладывает алерты 0x44 в общую гибридную раскладку:
// 0..63 ячейки (4 бита), 64..87 температуры (4 бита),
// 88..103 Warning, 104..119 Protection, 120..135 Fault, 136..151 Status.
func applyPacePack44(r *bmscontract.Telemetry, p []byte) {
	if len(p) < 4 {
		return
	}
	cc := int(p[2])
	o := 3
	if o+cc > len(p) {
		return
	}
	for i := 0; i < cc && i < bmscontract.MaxCells; i++ {
		for b := 0; b < 4; b++ {
			if p[o+i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, i*4+b)
			}
		}
	}
	o += cc
	if o >= len(p) {
		return
	}
	tc := int(p[o])
	o++
	if o+tc > len(p) {
		return
	}
	for i := 0; i < tc && i < 6; i++ {
		for b := 0; b < 4; b++ {
			if p[o+i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, 64+i*4+b)
			}
		}
	}
	o += tc
	o += 3 // charge/total/discharge state
	if o+9 > len(p) {
		return
	}
	status := p[o : o+9]
	// status[0..1] Warning, [2..3] Protection, [4..5] Fault, [6..7] Status.
	for i := 0; i < 2; i++ {
		for b := 0; b < 8; b++ {
			if status[i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, 88+i*8+b)
			}
			if status[2+i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, 104+i*8+b)
			}
			if status[4+i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, 120+i*8+b)
			}
			if status[6+i]&(1<<b) != 0 {
				setAlarmBit(&r.Alarm, 136+i*8+b)
			}
		}
	}
}

func containsAddr(candidates []int, want int) bool {
	for _, a := range candidates {
		if a == want {
			return true
		}
	}
	return false
}

func sourceName(t Transport) string {
	if x, ok := t.(interface{ SourceName() string }); ok {
		return x.SourceName()
	}
	return ""
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
