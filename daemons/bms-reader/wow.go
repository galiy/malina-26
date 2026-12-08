package main

// WOW — PACE RS485 mode 0D (WOW_RS485_Modbus_V1.3).
// Живой опрос PACE показал: 9600 8N1, Modbus RTU, slave 1, карта полностью
// совпадает с PACE-MODBUS (0x0000..0x00B3, SN 0x00A0).
//
// Поэтому это отдельный TypeID для отображения/совместимости, но
// автоматически отличить WOW от PACE-MODBUS по регистрам нельзя. Тип
// регистрируется после PACE-MODBUS; на PACE он останется PACE-MODBUS.
// Для настоящего WOW-устройства нужен внешний признак (модель/SN).

import (
	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type wowBMS struct{ paceModbusBMS }

func (wowBMS) TypeID() uint8 { return typeWOW }
func (wowBMS) Name() string  { return "WOW" }

func (wowBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	return paceModbusBMS{}.Probe(t, candidates)
}

func (wowBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	return paceModbusBMS{}.Poll(t, addr)
}
