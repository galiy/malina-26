package main

// VOLTRONIC — Voltronic LIB / BMS Modbus RS485 (PACE RS485 mode 03).
// Официальный документ: review/pace-p16s200a/protocols/voltronic/sources/.
// 9600 8N1, Modbus RTU. Регистры 0x0010..0x003F.
// МОSFET-статуса в документе нет — ключи не публикуем.

import (
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type voltronicBMS struct{}

func (voltronicBMS) TypeID() uint8      { return typeVoltronic }
func (voltronicBMS) Name() string       { return "VOLTRONIC" }
func (voltronicBMS) Framing() uint8     { return framingMRTU }
func (voltronicBMS) Speeds() []int      { return []int{9600} }
func (voltronicBMS) SupportsTCP() bool  { return false }
func (voltronicBMS) MissThreshold() int { return 3 }
func (voltronicBMS) MaxAddr() int       { return 16 }
func (voltronicBMS) MinAddr() int       { return 1 }

const (
	voltronicBaseReg = 0x0010
	voltronicQty     = 0x30 // 0x0010..0x003F
)

func voltronicReadBlock(t Transport, addr int, to time.Duration) ([]uint16, error) {
	// PACE/Voltronic отдаёт максимум 24 регистра на запрос (проверено live):
	// 0x0010..0x0027 + 0x0028..0x003F.
	a, err := voltronicReadChunk(t, addr, voltronicBaseReg, 24, to)
	if err != nil {
		return nil, err
	}
	time.Sleep(100 * time.Millisecond)
	b, err := voltronicReadChunk(t, addr, voltronicBaseReg+24, 24, to)
	if err != nil {
		return nil, err
	}
	return append(a, b...), nil
}

// voltronicReadChunk — Voltronic LIB: ответ содержит ДВУХБАЙТОВУЮ длину
// данных в **регистрах**, затем данные (length*2 байт). Это не стандартный
// Modbus-ответ с 1 байтом.
func voltronicReadChunk(t Transport, addr, reg, qty int, to time.Duration) ([]uint16, error) {
	if f, ok := t.(interface{ DrainInput() }); ok {
		f.DrainInput()
	}
	if err := t.Write(modbusBuildReqFn(addr, modbusFnReadHolding, reg, qty)); err != nil {
		return nil, err
	}
	t.SetReadTimeout(to)
	deadline := time.Now().Add(to)
	var acc []byte
	need := 0
	for time.Now().Before(deadline) {
		tmp := make([]byte, 512)
		n, err := t.Read(tmp)
		if n > 0 {
			acc = append(acc, tmp[:n]...)
		}
		if need == 0 && len(acc) >= 4 {
			if acc[0] != byte(addr) || acc[1] != modbusFnReadHolding {
				return nil, errGrowattProto
			}
			ln := int(binary.BigEndian.Uint16(acc[2:4]))
			if ln != qty {
				return nil, errGrowattProto
			}
			need = 4 + ln*2 + 2
		}
		if need > 0 && len(acc) >= need {
			frame := acc[:need]
			if modbusCRC(frame) != 0 {
				return nil, errGrowattProto
			}
			vals := make([]uint16, qty)
			for i := 0; i < qty; i++ {
				vals[i] = binary.BigEndian.Uint16(frame[4+i*2:])
			}
			return vals, nil
		}
		if err != nil {
			if err == errTimeout {
				return nil, errGrowattNoAnswer
			}
			return nil, err
		}
	}
	return nil, errGrowattNoAnswer
}

func (voltronicBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if len(candidates) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	var slots []probeSlot
	for _, adr := range candidates {
		if adr < 1 || adr > 16 {
			continue
		}
		v, err := voltronicReadBlock(t, adr, 250*time.Millisecond)
		if err != nil || !voltronicPlausible(v) {
			// Не сдаёмся после первого адреса: у Voltronic адрес может быть
			// не 1. Но после найденного устройства дальше не сканируем.
			continue
		}
		slots = append(slots, probeSlot{Addr: adr, Base: fmt.Sprintf("VOLTRONIC-%s-%d", sourceName(t), adr)})
		break
	}
	if len(slots) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	return probeResult{Kind: probeFound, Slots: slots}, nil
}

func voltronicCellMV(v uint16) int {
	// Документ: 0.1 В. На некоторых сборках встречается мВ — различаем по
	// диапазону, чтобы не публиковать 330000 мВ.
	if v >= 20 && v <= 60 {
		return int(v) * 100
	}
	return int(v)
}

func voltronicPlausible(v []uint16) bool {
	if len(v) < voltronicQty {
		return false
	}
	n := int(v[0])
	if n < 1 || n > 16 {
		return false
	}
	for i := 0; i < n; i++ {
		c := voltronicCellMV(v[1+i])
		if c < 1000 || c > 5000 {
			return false
		}
	}
	if v[0x22] < 100 || v[0x22] > 6000 { // 0x0032 voltage, 0.1 V
		return false
	}
	if v[0x23] > 100 { // 0x0033 SOC
		return false
	}
	return true
}

func voltronicAlarmReg(v uint16) uint16 {
	if v == 0xFFFF {
		return 0
	}
	return v
}

func voltronicSetProtects(a *[bmscontract.AlarmLen]byte, p1, p2 uint16, discharge bool) {
	// p1/p2 = Charge Protect / Charge Protect 2 либо Discharge Protect /
	// Discharge Protect 2. Маппим только реальные protection-биты.
	type bitMap struct{ src, dst uint }
	var m []bitMap
	if !discharge {
		m = []bitMap{
			{8, 104}, {9, 105}, {10, 106}, {11, 107}, {12, 108},
			{15, 109}, {3, 110}, {4, 111}, {5, 112}, {2, 113},
			{6, 114}, {7, 115},
		}
		if p2&(1<<2) != 0 { // OCCHw
			setAlarmBit(a, 117)
		}
		if p2&(1<<0) != 0 || p2&(1<<1) != 0 { // ShutdownByCmd/Shutdown
			setAlarmBit(a, 118)
		}
	} else {
		m = []bitMap{
			{14, 120}, {13, 121}, {12, 122}, {11, 123}, {10, 124},
			{4, 125}, {3, 126}, {2, 127}, {15, 129},
		}
		// Discharge Protect 2: AFEComm, Short, OCD2, 2NDOVP, DHT2,
		// ShutdownByCmd. CANID/reserved не считаем аварией.
		d2 := []struct{ src, dst uint }{
			{0, 130}, {1, 131}, {2, 132}, {4, 133}, {5, 134}, {6, 135},
		}
		for _, x := range d2 {
			if p2&(1<<x.src) != 0 {
				setAlarmBit(a, int(x.dst))
			}
		}
	}
	for _, x := range m {
		if p1&(1<<x.src) != 0 {
			setAlarmBit(a, int(x.dst))
		}
	}
}

func (voltronicBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr < 1 || addr > 16 {
		return zero, fmt.Errorf("voltronic: адрес %d", addr)
	}
	v, err := voltronicReadBlock(t, addr, defTimeout(t))
	if err != nil {
		return zero, err
	}
	if !voltronicPlausible(v) {
		return zero, errGrowattBadData
	}
	var r bmscontract.Telemetry
	n := int(v[0])
	if n > bmscontract.MaxCells {
		n = bmscontract.MaxCells
	}
	r.CellCount = uint8(n)
	for i := 0; i < n; i++ {
		r.CellsMV[i] = uint16(voltronicCellMV(v[1+i]))
	}
	// 0x0025 — число NTC, 0x0026.. — температуры 0.1 K. 0/0xFFFF —
	// «датчика нет/не реализовано», не публикуем −273 °C.
	tn := int(v[0x15])
	if tn > bmscontract.MaxTemps {
		tn = bmscontract.MaxTemps
	}
	validTemps := 0
	for i := 0; i < tn; i++ {
		raw := v[0x16+i]
		if raw == 0 || raw == 0xFFFF {
			continue
		}
		c := int16(raw) - 2731
		if c < -400 || c > 1000 {
			continue
		}
		r.TempsDC[validTemps] = c
		validTemps++
	}
	r.TempCount = uint8(validTemps)
	// 0x0030/0x0031 — charge/discharge current, 0.1 A; в контракт — 0.01 A,
	// разряд положительный.
	charge := int32(v[0x20])
	discharge := int32(v[0x21])
	r.CurrentDA = (discharge - charge) * 10
	// В документе 0.1 В, но live PACE/Voltronic отдаёт 0.01 В (5120 -> 51.20).
	// Для малых значений (<=1000) считаем 0.1 В.
	rawV := int(v[0x22])
	if rawV > 1000 {
		r.TotalCV = uint16(rawV)
	} else {
		r.TotalCV = uint16(rawV * 10)
	}
	r.PortCV = r.TotalCV
	r.SocDP = v[0x23] * 10
	if v[0x24] != 0xFFFF && v[0x25] != 0xFFFF {
		r.CapMAh = uint32(v[0x24])<<16 | uint32(v[0x25])
	}
	if v[0x2E] != 0xFFFF && v[0x2F] != 0xFFFF {
		r.RatedMAh = uint32(v[0x2E])<<16 | uint32(v[0x2F])
	}
	r.SohDP = 0 // протокол SOH не отдаёт
	// 0x0037/0x0038 — только документированные alarm-биты.
	// 0x0039/3A — charge protect, 0x003B/3C — discharge protect.
	// PRES/BoostNRDY/CANID и reserved не считаем авариями.
	chargeAlarm := voltronicAlarmReg(v[0x27]) & 0x000F
	dischargeAlarm := voltronicAlarmReg(v[0x28]) & 0x000F
	for i := 0; i < 4; i++ {
		if chargeAlarm&(1<<i) != 0 {
			setAlarmBit(&r.Alarm, 88+i)
		}
		if dischargeAlarm&(1<<i) != 0 {
			setAlarmBit(&r.Alarm, 92+i)
		}
	}
	voltronicSetProtects(&r.Alarm, voltronicAlarmReg(v[0x29]), voltronicAlarmReg(v[0x2A]), false)
	voltronicSetProtects(&r.Alarm, voltronicAlarmReg(v[0x2B]), voltronicAlarmReg(v[0x2C]), true)
	r.Mode = modeFromCurrent(r.CurrentDA)
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	return r, nil
}
