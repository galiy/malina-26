package main

import (
	"encoding/hex"
	"testing"
	"time"
)

type scriptTransport struct {
	resp [][]byte
	i    int
	wb   []byte
	to   time.Duration
	baud int
}

func (s *scriptTransport) Read(p []byte) (int, error) {
	if s.i >= len(s.resp) {
		return 0, errTimeout
	}
	n := copy(p, s.resp[s.i])
	s.i++
	return n, nil
}
func (s *scriptTransport) Write(p []byte) error           { s.wb = append(s.wb, p...); return nil }
func (s *scriptTransport) SetReadTimeout(d time.Duration) { s.to = d }
func (s *scriptTransport) Close() error                   { return nil }
func (s *scriptTransport) SourceName() string             { return "test" }
func (s *scriptTransport) Baud() int                      { return s.baud }

func pace42Info() []byte {
	return []byte{
		0x00, 0x01, 0x01, 0x0C, 0xE4, 0x01, 0x0B, 0xB8,
		0xFF, 0x9C, 0x14, 0x4D, 0x27, 0x10, 0x00, 0x7A,
		0xA8, 0x00, 0x07, 0x7A, 0xA8,
	}
}

func TestPaceRS232ProbePoll(t *testing.T) {
	sn := []byte("TESTBMS000000001    ")
	sn = append(sn, []byte("PACK                ")...)
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(1, 0, []byte("P16S200A-32108-1.01")),
		buildPaceResp(1, 0, sn),
		buildPaceResp(1, 0, pace42Info()),
	}}
	res, err := paceRS232BMS{}.Probe(tr, []int{1})
	if err != nil || res.Kind != probeFound || len(res.Slots) != 1 {
		t.Fatalf("probe: %+v %v", res, err)
	}
	if res.Slots[0].Base != "TESTBMS000000001" {
		t.Fatalf("base=%q", res.Slots[0].Base)
	}
	tr2 := &scriptTransport{resp: [][]byte{
		buildPaceResp(1, 0, pace42Info()),
		buildPaceResp(1, 0, []byte{0x00, 0x01, 0x01, 0x00, 0x00}),
	}}
	tel, err := paceRS232BMS{}.Poll(tr2, 1)
	if err != nil || tel.CellCount != 1 {
		t.Fatalf("poll: %+v %v", tel, err)
	}
}

func TestPacePylonProbe(t *testing.T) {
	info60 := make([]byte, 33)
	copy(info60[0:10], []byte("48100-9538"))
	copy(info60[10:30], []byte("ShenZhen PACE       "))
	info60[30], info60[31], info60[32] = 0, 9, 2
	sn93 := append([]byte{0x02}, []byte("TESTBMS000000002")...)
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(0x12, 0, info60),
		buildPaceResp(2, 0, sn93),
		buildPaceResp(2, 0, pace42Info()),
		buildPaceResp(3, 0, pace42Info()),
	}}
	res, err := pacePYLONBMS{}.Probe(tr, []int{2, 3})
	if err != nil || res.Kind != probeFound || len(res.Slots) != 2 {
		t.Fatalf("pylon probe: %+v %v", res, err)
	}
	if res.Slots[0].Base != "TESTBMS000000002[2]" || res.Slots[1].Base != "TESTBMS000000002[3]" {
		t.Fatalf("bases: %+v", res.Slots)
	}
}

func TestPaceModbusProbe(t *testing.T) {
	vals := make([]uint16, 32)
	vals[0] = 0xFF9C // -100 -> +100
	vals[1] = 5191
	vals[2] = 40
	vals[3] = 100
	for i := 0; i < 16; i++ {
		vals[15+i] = 3300
	}
	temps := []uint16{220, 221, 222, 223, 224, 225}
	sn := []uint16{0x5445, 0x5354, 0x424d, 0x5330, 0x3030, 0x3030, 0x3030, 0x3031, 0x2020, 0x2020}
	tr := &growattTestTransport{responses: [][]byte{
		modbusResp(1, vals),
		modbusResp(1, temps),
		modbusResp(1, sn),
	}}
	res, err := paceModbusBMS{}.Probe(tr, []int{1, 2})
	if err != nil || res.Kind != probeFound || len(res.Slots) != 1 {
		t.Fatalf("modbus probe: %+v %v", res, err)
	}
	if res.Slots[0].Base != "TESTBMS000000001" {
		t.Fatalf("base=%q", res.Slots[0].Base)
	}
}

func TestPaceRS485ABProbe(t *testing.T) {
	master := buildPaceResp(5, 0x90, nil) // мастер-кадр
	sn := append([]byte("TESTBMS000000001"), []byte("    ")...)
	tr := &scriptTransport{resp: [][]byte{
		master,
		buildPaceResp(1, 0, []byte("P16S200A")),
		buildPaceResp(1, 0, pace42Info()),
		buildPaceResp(1, 0, sn),
		buildPaceResp(2, 0, []byte("P16S200A")),
		buildPaceResp(2, 0, pace42Info()),
		buildPaceResp(2, 0, sn),
	}}
	res, err := paceRS485ABBMS{}.Probe(tr, []int{1, 2})
	if err != nil || res.Kind != probeFound || len(res.Slots) != 2 {
		t.Fatalf("ab probe: %+v %v", res, err)
	}
	if res.Slots[0].Addr != 1 || res.Slots[1].Addr != 2 {
		t.Fatalf("ab slots: %+v", res.Slots)
	}
}

func TestPaceRS485ABBaseAndStop(t *testing.T) {
	sn := append([]byte("TESTBMS000000001"), []byte("    ")...)
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(5, 0x90, nil),
		buildPaceResp(1, 0, []byte("P16S200A")),
		buildPaceResp(1, 0, pace42Info()),
		buildPaceResp(1, 0, sn),
	}}
	res, err := paceRS485ABBMS{}.Probe(tr, []int{1})
	if err != nil || res.Kind != probeFound || res.Slots[0].Base != "TESTBMS000000001" {
		t.Fatalf("ab base: %+v %v", res, err)
	}
	tr2 := &scriptTransport{resp: [][]byte{
		buildPaceResp(5, 0x90, nil),
		buildPaceResp(1, 0, []byte("P16S200A")),
		buildPaceResp(1, 4, nil), // 0x42 RTN != 0 -> stop
		buildPaceResp(2, 0, pace42Info()),
	}}
	res2, err := paceRS485ABBMS{}.Probe(tr2, []int{1, 2})
	if err != nil || res2.Kind != probeNotMine {
		t.Fatalf("ab stop: %+v %v", res2, err)
	}
}

func TestPaceModbusPoll(t *testing.T) {
	vals := make([]uint16, 32)
	vals[0] = 0xFF9C
	vals[1] = 5191
	vals[2] = 40
	vals[3] = 100
	vals[4], vals[5], vals[6], vals[7] = 1000, 3140, 3140, 7
	for i := 0; i < 16; i++ {
		vals[15+i] = 3300
	}
	temps := []uint16{220, 221, 222, 223, 224, 225}
	tr := &growattTestTransport{responses: [][]byte{modbusResp(1, vals), modbusResp(1, temps)}}
	tel, err := paceModbusBMS{}.Poll(tr, 1)
	if err != nil || tel.CurrentDA != 100 || tel.TotalCV != 5191 || tel.SocDP != 400 || tel.CellCount != 16 {
		t.Fatalf("modbus poll: %+v %v", tel, err)
	}
}

func TestPylonAndABPoll(t *testing.T) {
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(2, 0, pace42Info()),
		buildPaceResp(2, 0, []byte{0x00, 0x02, 0x01, 0x00, 0x00}),
	}}
	tel, err := pacePYLONBMS{}.Poll(tr, 2)
	if err != nil || tel.CellCount != 1 {
		t.Fatalf("pylon poll: %+v %v", tel, err)
	}
	tr2 := &scriptTransport{resp: [][]byte{
		buildPaceResp(2, 0, pace42Info()),
		buildPaceResp(2, 0, []byte{0x00, 0x02, 0x01, 0x00, 0x00}),
	}}
	tel2, err := paceRS485ABBMS{}.Poll(tr2, 2)
	if err != nil || tel2.CellCount != 1 {
		t.Fatalf("ab poll: %+v %v", tel2, err)
	}
}

func TestEnBmsStopsAtAdr0WithoutSN(t *testing.T) {
	tr := &scriptTransport{resp: [][]byte{buildPaceResp(0, 0, []byte("BAD"))}}
	res, err := enBMS{}.Probe(tr, []int{0, 1})
	if err != nil || res.Kind != probeNotMine {
		t.Fatalf("enbms no-sn: %+v %v", res, err)
	}
	if n := len(tr.wb); n > 40 {
		t.Fatalf("после ADR0 отправлено больше одного кадра: %d байт", n)
	}
}

func TestPaceRS485ABRejectsWithoutMaster(t *testing.T) {
	// PACE-ответы на C1/0x42 без мастер-кадров 0x90 не должны давать AB.
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(1, 0, []byte("P16S200A")),
		buildPaceResp(1, 0, pace42Info()),
		buildPaceResp(2, 0, []byte("P16S200A")),
		buildPaceResp(2, 0, pace42Info()),
	}}
	res, err := paceRS485ABBMS{}.Probe(tr, []int{1, 2})
	if err != nil || res.Kind != probeNotMine {
		t.Fatalf("AB без 0x90: %+v %v", res, err)
	}
}

func pylonNoDesignInfo() []byte {
	info := make([]byte, 57)
	info[0], info[1], info[2] = 0, 2, 16
	o := 3
	for i := 0; i < 16; i++ {
		info[o], info[o+1] = 0x0C, 0xAB
		o += 2
	}
	info[o] = 5
	o++
	for i := 0; i < 5; i++ {
		info[o], info[o+1] = 0x0B, 0x8E
		o += 2
	}
	// current, voltage, remain, custom, full, cycles; design отсутствует
	copy(info[o:], []byte{0xFF, 0xF9, 0xCA, 0xB9, 0x2E, 0x88, 0x02, 0x7A, 0xA8, 0x00, 0x00})
	return info
}

func TestPacePylonNoDesign(t *testing.T) {
	tel, err := parsePylonPack42(pylonNoDesignInfo())
	if err != nil {
		t.Fatal(err)
	}
	if tel.CellCount != 16 || tel.TempCount != 5 || tel.CapMAh == 0 {
		t.Fatalf("pylon no-design: %+v", tel)
	}
	if tel.RatedMAh != 0 || tel.SohDP != 0 {
		t.Fatalf("design must be absent: %+v", tel)
	}
}

func TestPacePylonProbeNoDesign(t *testing.T) {
	info60, _ := hex.DecodeString("34383130302D393533385368656E5A68656E20504143452020202020202000090100000000000000000000000000000000")
	sn93 := append([]byte{0x02}, []byte("TESTBMS00000001")...)
	tr := &scriptTransport{resp: [][]byte{
		buildPaceResp(0x12, 0, info60),
		buildPaceResp(2, 0, sn93),
		buildPaceResp(2, 0, pylonNoDesignInfo()),
	}}
	res, err := pacePYLONBMS{}.Probe(tr, []int{2, 3})
	if err != nil || res.Kind != probeFound || len(res.Slots) != 1 {
		t.Fatalf("pylon real no-design probe: %+v %v", res, err)
	}
}

func TestEnBMSPylonGuard(t *testing.T) {
	info60 := make([]byte, 33)
	copy(info60[0:10], []byte("48100-9538"))
	copy(info60[10:30], []byte("ShenZhen PACE       "))
	info60[30], info60[31], info60[32] = 0, 9, 1
	tr := &scriptTransport{baud: 9600, resp: [][]byte{
		buildPaceResp(0, 0, []byte("EMU110110S-XXXX-YYMMDD-00001")),
		buildPaceResp(0x12, 0, info60),
	}}
	res, err := enBMS{}.Probe(tr, []int{0})
	if err != nil || res.Kind != probeNotMine {
		t.Fatalf("EnBMS должен уступить PYLON: %+v %v", res, err)
	}
}
