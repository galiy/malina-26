package main

import (
	"testing"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

func voltronicResp(addr byte, vals []uint16) []byte {
	f := []byte{addr, 3, 0, byte(len(vals))}
	for _, v := range vals {
		f = append(f, byte(v>>8), byte(v))
	}
	c := modbusCRC(f)
	return append(f, byte(c), byte(c>>8))
}

func modbusRespFn(addr, fc byte, vals []uint16) []byte {
	f := []byte{addr, fc, byte(len(vals) * 2)}
	for _, v := range vals {
		f = append(f, byte(v>>8), byte(v))
	}
	c := modbusCRC(f)
	return append(f, byte(c), byte(c>>8))
}

func voltronicBlock() []uint16 {
	v := make([]uint16, voltronicQty)
	v[0] = 2            // 2 cells
	v[1], v[2] = 33, 34 // 3.3/3.4 V (0.1 V)
	v[0x15] = 1
	v[0x16] = 2981 // 25.0 C
	v[0x20] = 10   // charge 1.0 A
	v[0x21] = 30   // discharge 3.0 A
	v[0x22] = 532  // 53.2 V
	v[0x23] = 47   // SOC
	v[0x24], v[0x25] = 0, 31400
	v[0x2E], v[0x2F] = 0, 31400
	return v
}

func TestVoltronicProbePoll(t *testing.T) {
	b := voltronicBlock()
	resp := [][]byte{voltronicResp(1, b[:24]), voltronicResp(1, b[24:])}
	tr := &scriptTransport{resp: resp}
	res, err := voltronicBMS{}.Probe(tr, []int{1})
	if err != nil || res.Kind != probeFound {
		t.Fatalf("probe: %+v %v", res, err)
	}
	tr2 := &scriptTransport{resp: resp}
	tel, err := voltronicBMS{}.Poll(tr2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tel.CellCount != 2 || tel.CellsMV[0] != 3300 || tel.TotalCV != 5320 || tel.SocDP != 470 {
		t.Fatalf("tel: %+v", tel)
	}
	if tel.CurrentDA != 200 { // (3.0 - 1.0) A -> 2.00 A, разряд +
		t.Fatalf("current=%d", tel.CurrentDA)
	}
}

func seBlock() []uint16 {
	v := make([]uint16, seQty)
	v[10] = 5320
	v[12] = 1986
	v[14] = 470
	v[20] = 100
	v[21] = 3140
	v[22], v[23] = 231, 218
	v[24], v[25] = 3340, 3314
	return v
}

func seSNBlock() []uint16 {
	v := make([]uint16, 13)
	s := "3210811641BES"
	for i := 0; i < 13 && i < len(s); i++ {
		v[i] = uint16(s[i])
	}
	return v
}

func TestSEProbePoll(t *testing.T) {
	tr := &scriptTransport{resp: [][]byte{
		modbusRespFn(1, 4, seBlock()),   // probe block
		modbusRespFn(1, 4, seSNBlock()), // seSerial
	}}
	res, err := seBMS{}.Probe(tr, []int{1})
	if err != nil || res.Kind != probeFound || res.Slots[0].Base != "3210811641BES" {
		t.Fatalf("probe: %+v %v", res, err)
	}
	tr2 := &scriptTransport{resp: [][]byte{modbusRespFn(1, 4, seBlock())}}
	tel, err := seBMS{}.Poll(tr2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tel.TotalCV != 5320 || tel.SocDP != 470 || tel.SohDP != 1000 || tel.CapMAh != 314000 {
		t.Fatalf("tel: %+v", tel)
	}
	if tel.CellCount != 16 || tel.CellsMV[0] != 3340 || tel.CellsMV[1] != 3314 {
		t.Fatalf("cells: %+v", tel.CellsMV)
	}
	sum := 0
	for i := 0; i < 16; i++ {
		sum += int(tel.CellsMV[i])
	}
	if sum != 53200 {
		t.Fatalf("cell sum=%d", sum)
	}
	if tel.CurrentDA != -1986 {
		t.Fatalf("current=%d", tel.CurrentDA)
	}
}

func TestWOWType(t *testing.T) {
	if got := (wowBMS{}).TypeID(); got != typeWOW {
		t.Fatalf("type=%d", got)
	}
	if got := (wowBMS{}).Name(); got != "WOW" {
		t.Fatalf("name=%q", got)
	}
}

var _ = time.Second
var _ = bmscontract.Telemetry{}

func TestSEActualRaw(t *testing.T) {
	v := []uint16{0x0100, 0, 0x1680, 0, 0x1180, 0, 0x4c2c, 0,
		0x4c2c, 0, 0x14af, 0xffff, 0xf6eb, 0x010c, 0x033e, 0x0006,
		0, 0, 0x0008, 0, 0x0064, 0x0c44, 0x0118, 0x0101,
		0x0cf4, 0x0ce1, 0, 0x2710, 0, 0x2710, 0x000a, 0x000a}
	if !sePlausible(v) {
		t.Fatal("actual SE block not plausible")
	}
	sn := []uint16{0x0033, 0x0032, 0x0031, 0x0030, 0x0038, 0x0031, 0x0031, 0x0036, 0x0034, 0x0031, 0x0042, 0x0045, 0x0053}
	tr := &scriptTransport{resp: [][]byte{modbusRespFn(1, 4, v), modbusRespFn(1, 4, sn)}}
	res, err := seBMS{}.Probe(tr, []int{1})
	if err != nil || res.Kind != probeFound {
		t.Fatalf("actual SE probe: %+v %v", res, err)
	}
}
