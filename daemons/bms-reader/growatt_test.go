package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

// growattTestTransport отдаёт заранее заданные ответы по одному на Write/Read.
type growattTestTransport struct {
	responses [][]byte
	rp        int
	idx       int
	wb        []byte
	last      []byte
	source    string
	to        time.Duration
}

func (t *growattTestTransport) Read(p []byte) (int, error) {
	// Новые PACE-пробы на этом же порту не должны получать Modbus-ответы.
	if len(t.last) < 8 || t.last[1] != modbusFnReadHolding {
		return 0, errTimeout
	}
	if t.idx >= len(t.responses) {
		return 0, errTimeout
	}
	r := t.responses[t.idx]
	if len(r) == 0 {
		t.idx++
		return 0, errTimeout
	}
	if t.rp >= len(r) {
		t.idx++
		t.rp = 0
		return 0, errTimeout
	}
	n := copy(p, r[t.rp:])
	t.rp += n
	if t.rp >= len(r) {
		t.idx++
		t.rp = 0
	}
	return n, nil
}

func (t *growattTestTransport) Write(p []byte) error {
	t.wb = append(t.wb, p...)
	t.last = append([]byte(nil), p...)
	return nil
}
func (t *growattTestTransport) SetReadTimeout(d time.Duration) { t.to = d }
func (t *growattTestTransport) Close() error                   { return nil }
func (t *growattTestTransport) SourceName() string             { return t.source }

func modbusResp(addr byte, vals []uint16) []byte {
	f := []byte{addr, modbusFnReadHolding, byte(len(vals) * 2)}
	for _, v := range vals {
		f = append(f, byte(v>>8), byte(v))
	}
	crc := modbusCRC(f)
	return append(f, byte(crc), byte(crc>>8))
}

func modbusExc(addr, code byte) []byte {
	f := []byte{addr, modbusFnReadHolding | 0x80, code}
	crc := modbusCRC(f)
	return append(f, byte(crc), byte(crc>>8))
}

func growattState() []uint16 {
	return []uint16{
		100, 5500, 140, 19, 0, // SOC V I T maxI
		31386, 31400, 257, 145, 42, // rem FCC YW delta cycles
		256, 100, 5760, 0, 19500, 0, // box SOH CV warn maxDis extErr
	}
}

func growattCells() []uint16 {
	c := make([]uint16, 16)
	for i := range c {
		c[i] = 3437
	}
	return c
}

func TestGrowattStatePlausible(t *testing.T) {
	if !growattStatePlausible(growattState()) {
		t.Fatal("валидный state отвергнут")
	}
	bad := growattState()
	bad[1] = 0 // V=0
	if growattStatePlausible(bad) {
		t.Fatal("V=0 принят")
	}
	bad = growattState()
	bad[3] = 0xFEFF // T=-257
	if growattStatePlausible(bad) {
		t.Fatal("T=-257 принят")
	}
	bad = growattState()
	bad[6] = 0 // FCC=0
	if growattStatePlausible(bad) {
		t.Fatal("FCC=0 принят")
	}
}

func TestGrowattCellsPlausible(t *testing.T) {
	if !growattCellsPlausible(growattCells(), 5500) {
		t.Fatal("валидные ячейки отвергнуты")
	}
	bad := growattCells()
	bad[0] = 0
	if growattCellsPlausible(bad, 5500) {
		t.Fatal("нулевая ячейка принята")
	}
	bad = growattCells()
	bad[0] = 6000
	if growattCellsPlausible(bad, 5500) {
		t.Fatal("ячейка 6000 мВ принята")
	}
	if growattCellsPlausible(growattCells(), 7000) {
		t.Fatal("несовпадение суммы с пакетом принято")
	}
}

func TestGrowattToContract(t *testing.T) {
	tel, err := growattToContract(growattState(), growattCells())
	if err != nil {
		t.Fatal(err)
	}
	if tel.CellCount != 16 || tel.CellsMV[0] != 3437 {
		t.Fatalf("ячейки: %+v", tel)
	}
	if tel.CurrentDA != -140 {
		t.Fatalf("current_da = %d, ожидалось -140 (заряд −)", tel.CurrentDA)
	}
	if tel.TempsDC[0] != 190 || tel.SocDP != 1000 || tel.SohDP != 1000 {
		t.Fatalf("temp/soc/soh: %d/%d/%d", tel.TempsDC[0], tel.SocDP, tel.SohDP)
	}
	if tel.TotalCV != 5500 || tel.PortCV != 5500 {
		t.Fatalf("напряжения: %d/%d", tel.TotalCV, tel.PortCV)
	}
	if tel.CapMAh != 314000 || tel.RemainingMAh != 313860 || tel.RatedMAh != 314000 {
		t.Fatalf("ёмкости: %d/%d/%d", tel.CapMAh, tel.RemainingMAh, tel.RatedMAh)
	}
	if tel.Cycles != 42 {
		t.Fatalf("cycles = %d, ожидалось 42", tel.Cycles)
	}
	if tel.Mode != bmscontract.ModeCharge {
		t.Fatalf("mode = %d, ожидался charge", tel.Mode)
	}
	if tel.Alarm[0] != 0 || tel.Alarm[1] != 0 {
		t.Fatalf("alarm: %v", tel.Alarm[:2])
	}
	if tel.PowerW >= 0 {
		t.Fatalf("power_w = %d, при заряде ожидался отрицательный", tel.PowerW)
	}
}

func TestGrowattAlarmMapping(t *testing.T) {
	st := growattState()
	st[13] = 0x2005 // bits 0,2,13 (и bit 13 типа — маска в прокси)
	tel, err := growattToContract(st, growattCells())
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(tel.Alarm[:2]) != 0x2005 {
		t.Fatalf("alarm = %#x", binary.LittleEndian.Uint16(tel.Alarm[:2]))
	}
}

func TestGrowattProbeFoundPortBase(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	tr := &growattTestTransport{
		source:    "usb-1.4.4.3",
		responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, []uint16{0, 0, 0, 0})},
	}
	res, err := growattBMS{}.Probe(tr, []int{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != probeFound || len(res.Slots) != 1 || res.Slots[0].Addr != 1 {
		t.Fatalf("probe: %+v", res)
	}
	if res.Slots[0].Base != "Growatt-usb-1.4.4.3" {
		t.Fatalf("base = %q", res.Slots[0].Base)
	}
}

func TestGrowattProbeSNBase(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	// "ABCDEFGH" в 4 регистрах.
	sn := []uint16{0x4142, 0x4344, 0x4546, 0x4748}
	tr := &growattTestTransport{
		responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, sn)},
	}
	res, err := growattBMS{}.Probe(tr, []int{1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != probeFound || res.Slots[0].Base != "ABCDEFGH" {
		t.Fatalf("probe: %+v", res)
	}
}

func TestGrowattProbeNotMine(t *testing.T) {
	tr := &growattTestTransport{
		responses: [][]byte{modbusResp(1, []uint16{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})},
	}
	res, _ := growattBMS{}.Probe(tr, []int{1})
	if res.Kind != probeNotMine {
		t.Fatalf("kind = %d, ожидался notMine", res.Kind)
	}
}

func TestGrowattProbeException(t *testing.T) {
	tr := &growattTestTransport{responses: [][]byte{modbusExc(1, 2)}}
	res, _ := growattBMS{}.Probe(tr, []int{1})
	if res.Kind != probeNotMine {
		t.Fatalf("kind = %d, ожидался notMine", res.Kind)
	}
}

func TestGrowattProbeNoAnswer(t *testing.T) {
	tr := &growattTestTransport{}
	res, _ := growattBMS{}.Probe(tr, []int{1})
	if res.Kind != probeNoAnswer {
		t.Fatalf("kind = %d, ожидался noAnswer", res.Kind)
	}
}

func TestGrowattProbeIgnoresAddr0(t *testing.T) {
	tr := &growattTestTransport{}
	res, _ := growattBMS{}.Probe(tr, []int{0})
	if res.Kind != probeNoAnswer {
		t.Fatalf("kind = %d", res.Kind)
	}
	if len(tr.wb) != 0 {
		t.Fatalf("была передача на addr 0: %x", tr.wb)
	}
}

func TestGrowattPoll(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	tr := &growattTestTransport{responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, growattCells())}}
	tel, err := growattBMS{}.Poll(tr, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tel.CurrentDA != -140 || tel.SocDP != 1000 || tel.CellCount != 16 {
		t.Fatalf("poll: %+v", tel)
	}
}

func TestGrowattPollInvalidCells(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	cells := growattCells()
	cells[0] = 0
	tr := &growattTestTransport{responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, cells)}}
	if _, err := (growattBMS{}).Poll(tr, 1); err == nil {
		t.Fatal("ожидалась ошибка невалидных ячеек")
	}
}

func TestGrowattPollDoesNotReadSN(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	tr := &growattTestTransport{responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, growattCells())}}
	if _, err := (growattBMS{}).Poll(tr, 1); err != nil {
		t.Fatal(err)
	}
	// ровно два запроса: state и cells, без 0x0009
	if len(tr.wb) != 16 {
		t.Fatalf("запросов %d байт, ожидалось 16 (2×8)", len(tr.wb))
	}
}

func TestTypeSupportsBaud(t *testing.T) {
	if !typeSupportsBaud(growattBMS{}, 9600) || !typeSupportsBaud(growattBMS{}, 19200) {
		t.Fatal("growatt должен поддерживать 9600/19200")
	}
	if typeSupportsBaud(enBMS{}, 9600) {
		t.Fatal("enBMS не должен пробоваться на 9600")
	}
	if !typeSupportsBaud(enBMS{}, 19200) {
		t.Fatal("enBMS должен пробоваться на 19200")
	}
	if !typeSupportsBaud(enBMS{}, 0) {
		t.Fatal("TCP (baud=0) должен пробовать все типы")
	}
}

func TestGrowattBuildReqKnownCRC(t *testing.T) {
	cases := []struct {
		reg, qty int
		want     string
	}{
		{0x0015, 16, "01030015001055c2"},
		{0x0071, 16, "010300710010141d"},
		{0x0009, 4, "010300090004940b"},
	}
	for _, c := range cases {
		got := hex.EncodeToString(growattBuildReq(1, c.reg, c.qty))
		if got != c.want {
			t.Fatalf("req reg %#x qty %d = %s, ожидалось %s", c.reg, c.qty, got, c.want)
		}
	}
}

func TestGrowattSourceNames(t *testing.T) {
	if got := serialSourceName("/dev/definitely-not-exists"); got != "definitely-not-exists" {
		t.Fatalf("serialSourceName fallback = %q", got)
	}
	if got := (&tcpTransport{name: "1.2.3.4:502"}).SourceName(); got != "1.2.3.4:502" {
		t.Fatalf("tcp SourceName = %q", got)
	}
}

func TestGrowattAllCandidates(t *testing.T) {
	got := allCandidates(growattBMS{})
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("allCandidates(Growatt) = %v, ожидалось [1]", got)
	}
}

func TestProbeAllSkipsOtherTypesAt9600(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	// Нет ответа: на 9600 должен остаться только Modbus-запрос Growatt,
	// без PACE-кадров EnBMS (символ '~') и без чтения AntBMS.
	tr := &growattTestTransport{}
	o := &orchestrator{}
	bt, _, _ := o.probeAll(tr, 9600)
	if bt != nil {
		t.Fatalf("на молчащем порту найден тип %v", bt.Name())
	}
	if !bytes.Contains(tr.wb, growattBuildReq(1, growattStateReg, growattStateQty)) {
		t.Fatal("Growatt state-запрос не отправлен")
	}
	if bytes.Contains(tr.wb, []byte("46A4")) {
		t.Fatal("на 9600 отправлен EnBMS-кадр (A4)")
	}
}

func TestProbeAllFindsGrowattAt9600(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	tr := &growattTestTransport{
		source:    "usb-x",
		responses: [][]byte{modbusResp(1, growattState()), modbusResp(1, []uint16{0, 0, 0, 0})},
	}
	o := &orchestrator{}
	bt, slots, _ := o.probeAll(tr, 9600)
	if bt == nil || bt.TypeID() != typeGrowatt || len(slots) != 1 || slots[0].Addr != 1 {
		t.Fatalf("probeAll: bt=%v slots=%+v", bt, slots)
	}
}

func TestCompactByPath(t *testing.T) {
	in := "pci-0000:09:00.3-usb-0:1.4.4.3:1.0-port0"
	if got := compactByPath(in); got != "0:1.4.4.3:1.0-port0" {
		t.Fatalf("compactByPath = %q", got)
	}
	if got := compactByPath("ttyUSB0"); got != "ttyUSB0" {
		t.Fatalf("compactByPath fallback = %q", got)
	}
}
