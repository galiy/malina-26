package main

// Growatt (Vektor) — Modbus RTU, 9600/19200, slave 1, блок состояния
// 0x0015×16 и блок ячеек 0x0071×16. docs/bms/growatt-vektor.md.
//
// Знак тока: BMS в Growatt-режиме отдаёт заряд «+», контракт — заряд «−»,
// поэтому при маппинге инвертируем (docs/bms-reader.md §1).

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

const (
	growattSlave = 1

	growattStateReg = 0x0015
	growattCellReg  = 0x0071
	growattSNReg    = 0x0009 // Bar Code, 4 регистра = 8 байт
	growattStateQty = 16
	growattCellQty  = 16
	growattSNQty    = 4

	// growattProbeTimeout — таймаут одного запроса при пробе (arch §10).
	growattProbeTimeout = 200 * time.Millisecond
)

// growattGap — пауза между запросами к BMS. По эксперименту 0 мс теряет
// следующий ответ, 50 мс уже стабильно; берём 100 мс с запасом.
// Переменная, чтобы тесты могли выставить 0.
var growattGap = 100 * time.Millisecond

var (
	errGrowattNoAnswer  = errors.New("growatt: нет ответа")
	errGrowattProto     = errors.New("growatt: битый кадр")
	errGrowattException = errors.New("growatt: Modbus exception")
	errGrowattBadData   = errors.New("growatt: недостоверные данные")
)

// growattBMS — тип BMS Growatt/Vektor.
type growattBMS struct{}

func (growattBMS) TypeID() uint8  { return typeGrowatt }
func (growattBMS) Name() string   { return "Growatt-Vektor" }
func (growattBMS) Framing() uint8 { return framingMRTU }
func (growattBMS) Speeds() []int  { return []int{9600, 19200} }

// MissThreshold: активная шина — снимаем слот после 3 подряд неудач (как EnBMS).
func (growattBMS) MissThreshold() int { return 3 }

// MaxAddr — старший адрес. По требованию адрес всегда 1.
func (growattBMS) MaxAddr() int { return growattSlave }

// MinAddr — младший адрес для рескана: у Growatt всегда 1, адрес 0 не пробуем.
func (growattBMS) MinAddr() int { return growattSlave }

// Probe — отпечаток: ответ на 0x0015×16 + правдоподобные поля.
// Только адрес 1. После успешной проверки однократно читает Bar Code для BASE.
func (growattBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if !growattHasCandidate(candidates, growattSlave) {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	st, err := growattReadBlock(t, growattSlave, growattStateReg, growattStateQty, growattProbeTimeout)
	if err != nil {
		if errors.Is(err, errGrowattException) {
			return probeResult{Kind: probeNotMine}, nil
		}
		return probeResult{Kind: probeNoAnswer}, nil
	}
	if !growattStatePlausible(st) {
		return probeResult{Kind: probeNotMine}, nil
	}
	base := growattBase(t)
	return probeResult{Kind: probeFound, Slots: []probeSlot{{Addr: growattSlave, Base: base}}}, nil
}

// Poll — state 0x0015×16, пауза, cells 0x0071×16. SN здесь не читается.
func (growattBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr != growattSlave {
		return zero, fmt.Errorf("growatt: адрес %d, ожидался %d", addr, growattSlave)
	}
	st, err := growattReadBlock(t, addr, growattStateReg, growattStateQty, defTimeout(t))
	if err != nil {
		return zero, err
	}
	if !growattStatePlausible(st) {
		return zero, errGrowattBadData
	}
	if growattGap > 0 {
		time.Sleep(growattGap)
	}
	cells, err := growattReadBlock(t, addr, growattCellReg, growattCellQty, defTimeout(t))
	if err != nil {
		return zero, err
	}
	return growattToContract(st, cells)
}

func growattHasCandidate(candidates []int, want int) bool {
	for _, a := range candidates {
		if a == want {
			return true
		}
	}
	return false
}

// growattBase — BASE устройства: SN, если BMS его отдаёт, иначе привязка к порту.
func growattBase(t Transport) string {
	if sn := growattSerial(t); sn != "" {
		return sn
	}
	name := ""
	if x, ok := t.(interface{ SourceName() string }); ok {
		name = x.SourceName()
	}
	if name == "" {
		return "Growatt"
	}
	return "Growatt-" + name
}

// growattSerial читает Bar Code 0x0009×4. Пустая строка — SN нет/невалиден.
func growattSerial(t Transport) string {
	if growattGap > 0 {
		time.Sleep(growattGap)
	}
	vals, err := growattReadBlock(t, growattSlave, growattSNReg, growattSNQty, growattProbeTimeout)
	// Пауза после ЛЮБОЙ попытки SN: BMS нужно время, иначе первый Poll сразу
	// за Probe получает таймаут (проверено на железе). Даже при ошибке чтения
	// транзакция могла уйти, поэтому пауза обязательна.
	if growattGap > 0 {
		time.Sleep(growattGap)
	}
	if err != nil {
		return ""
	}
	b := make([]byte, 0, len(vals)*2)
	for _, v := range vals {
		b = append(b, byte(v>>8), byte(v))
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

// --- Modbus RTU -----------------------------------------------------------

const modbusFnReadHolding = 0x03

// modbusCRC — CRC16 Modbus (poly 0xA001, init 0xFFFF).
func modbusCRC(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, c := range b {
		crc ^= uint16(c)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

func growattBuildReq(addr, reg, qty int) []byte {
	f := []byte{byte(addr), modbusFnReadHolding, byte(reg >> 8), byte(reg), byte(qty >> 8), byte(qty)}
	crc := modbusCRC(f)
	return append(f, byte(crc), byte(crc>>8))
}

// growattReadBlock отправляет 0x03 и читает ровно один ответ.
func growattReadBlock(t Transport, addr, reg, qty int, to time.Duration) ([]uint16, error) {
	// Сброс входа: после таймаута опоздавший ответ BMS не должен быть принят
	// за ответ на следующий запрос (state/cells).
	if f, ok := t.(interface{ DrainInput() }); ok {
		f.DrainInput()
	}
	if err := t.Write(growattBuildReq(addr, reg, qty)); err != nil {
		return nil, err
	}
	t.SetReadTimeout(to)
	deadline := time.Now().Add(to)
	var acc []byte
	need := 0
	for time.Now().Before(deadline) {
		tmp := make([]byte, 256)
		n, err := t.Read(tmp)
		if n > 0 {
			acc = append(acc, tmp[:n]...)
		}
		if need == 0 && len(acc) >= 3 {
			if acc[0] != byte(addr) || (acc[1] != modbusFnReadHolding && acc[1]&0x80 == 0) {
				return nil, errGrowattProto
			}
			if acc[1]&0x80 != 0 {
				need = 5
			} else {
				if int(acc[2]) != qty*2 {
					return nil, errGrowattProto
				}
				need = 3 + int(acc[2]) + 2
			}
		}
		if need > 0 && len(acc) >= need {
			frame := acc[:need]
			if modbusCRC(frame) != 0 {
				return nil, errGrowattProto
			}
			if frame[1]&0x80 != 0 {
				return nil, errGrowattException
			}
			vals := make([]uint16, qty)
			for i := 0; i < qty; i++ {
				vals[i] = binary.BigEndian.Uint16(frame[3+i*2:])
			}
			return vals, nil
		}
		if err != nil {
			if errors.Is(err, errTimeout) {
				return nil, errGrowattNoAnswer
			}
			return nil, err
		}
	}
	return nil, errGrowattNoAnswer
}

// --- Проверки и маппинг ---------------------------------------------------

// growattStatePlausible — правдоподобие блока 0x0015×16.
func growattStatePlausible(v []uint16) bool {
	if len(v) < 16 {
		return false
	}
	soc := int(v[0])
	pack := int(v[1])
	temp := int(int16(v[3]))
	rem := int(v[5])
	fcc := int(v[6])
	soh := int(v[11])
	cv := int(v[12])
	return soc >= 0 && soc <= 100 &&
		pack >= 3000 && pack <= 7000 &&
		temp >= -40 && temp <= 100 &&
		rem > 0 && fcc > 0 && rem <= fcc &&
		soh >= 0 && soh <= 100 &&
		cv >= 3000 && cv <= 7000
}

// growattCellsPlausible — 16 ячеек и их сумма сходится с напряжением пакета.
func growattCellsPlausible(cells []uint16, packRaw int) bool {
	if len(cells) != growattCellQty || packRaw <= 0 {
		return false
	}
	sum := 0
	for _, c := range cells {
		if c == 0 || c < 1000 || c > 5000 {
			return false
		}
		sum += int(c)
	}
	diff := sum - packRaw*10
	if diff < 0 {
		diff = -diff
	}
	return diff <= 1000
}

// growattToContract раскладывает блоки в контракт (107 Б).
func growattToContract(st, cells []uint16) (bmscontract.Telemetry, error) {
	var r bmscontract.Telemetry
	if !growattStatePlausible(st) {
		return r, errGrowattBadData
	}
	if !growattCellsPlausible(cells, int(st[1])) {
		return r, errGrowattBadData
	}
	r.CellCount = growattCellQty
	copy(r.CellsMV[:], cells)
	r.TempCount = 1
	r.TempsDC[0] = int16(st[3]) * 10 // °C → 0.1 °C
	// BMS: заряд «+»; контракт: заряд «−» → инверсия.
	r.CurrentDA = -int32(int16(st[2]))
	r.TotalCV = st[1]
	r.PortCV = st[1]
	r.SocDP = st[0] * 10
	r.SohDP = st[11] * 10
	r.CapMAh = uint32(st[6]) * 10
	r.RemainingMAh = uint32(st[5]) * 10
	r.RatedMAh = uint32(st[6]) * 10
	r.Cycles = st[9]
	r.Mode = modeFromCurrent(r.CurrentDA)
	// Warning: 16 бит LSB-first в alarm[0..1] (bits 0..13 — тревоги,
	// bits 14..15 — тип АКБ; bms-proxy маскирует 0x3FFF).
	r.Alarm[0] = byte(st[13])
	r.Alarm[1] = byte(st[13] >> 8)
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	return r, nil
}
