package main

import (
	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

// Внутренние коды типов BMS.
const (
	typeAntBMS      uint8 = 1
	typeEnBMS       uint8 = 2
	typeGrowatt     uint8 = 3
	typePaceRS232   uint8 = 4
	typePaceModbus  uint8 = 5
	typePaceRS485AB uint8 = 6
	typePacePYLON   uint8 = 7
	typeVoltronic   uint8 = 8
	typeSE          uint8 = 9
	// 10 зарезервирован под LUXPOWER_V03 (вне текущего скоупа).
)

// probeKind — результат пробы одного типа (arch §19).
type probeKind uint8

const (
	probeFound    probeKind = iota // устройство наше
	probeNotMine                   // семейство ответило, но не наше
	probeNoAnswer                  // ответа нет
)

// probeSlot — найденный слот (для шинных типов — адрес; для «нулевых» — 0).
type probeSlot struct {
	Addr int
	Base string // BASE для ID (arch §9)
}

// probeResult — итог probe типа.
type probeResult struct {
	Kind  probeKind
	Slots []probeSlot
}

// bmsType — тип BMS: проба и опрос одного слота.
type bmsType interface {
	TypeID() uint8
	Name() string
	Framing() uint8 // framingNative / framingMRTU / framingMTCP
	// Speeds — список скоростей COM для этого типа (оркестратор перебирает).
	Speeds() []int
	// MissThreshold — число подряд неудачных опросов до снятия слота
	// (активные шинные типы — >1; пассивные — 2 подряд пустых окна, arch §10).
	MissThreshold() int
	// MaxAddr — старший адрес шины (0 у неадресуемых/пассивных типов).
	MaxAddr() int
	// Probe распознаёт свои устройства на открытом источнике (порт/скорость —
	// задаёт оркестратор). candidates — адреса в порядке обхода: оркестратор
	// передаёт либо весь диапазон (новая шина), либо один кандидат-дырку.
	// На шинных типах после первого найденного устройства обход прекращается
	// на первом промахе (arch §6.4).
	Probe(t Transport, candidates []int) (probeResult, error)
	// Poll опрашивает один слот (addr) и возвращает контракт телеметрии.
	Poll(t Transport, addr int) (bmscontract.Telemetry, error)
}

// bmsTypesOrder — порядок probe (arch §19, ТЗ §3.5).
// 9600: AB → Growatt → EnBMS → PYLON → RS232 → MODBUS → VOLTRONIC.
// 19200: Growatt → AntBMS (пассивный) → EnBMS → SCHNEIDER-ELECTRIC.
// Режим RS485 0D WOW намеренно не выделяется: его карта совпадает с
// PACE-MODBUS, отдельного TypeID нет.
// Новые/редкие протоколы стоят в конце соответствующей скорости: сначала
// проверяются массовые типы, затем новые.
// PACE-типы отфильтровываются по Speeds; Ant/EnBMS — по 19200.
var bmsTypesOrder = []bmsType{
	// На 9600 AB-probe первым: он должен увидеть мастер-трафик 0x90
	// до Growatt/PACE-проб. На 19200 AB отфильтровывается по Speeds.
	paceRS485ABBMS{},
	growattBMS{},
	antBMS{},
	enBMS{},
	pacePYLONBMS{},
	paceRS232BMS{},
	paceModbusBMS{},
	voltronicBMS{},
	seBMS{},
}
