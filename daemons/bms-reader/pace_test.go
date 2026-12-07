package main

import (
	"encoding/hex"
	"testing"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

func TestBuildPaceVer(t *testing.T) {
	got := string(buildPaceVer(0x25, 1, 0xC2, nil))
	if got != "~250146C20000FD99\r" {
		t.Fatalf("buildPaceVer = %q", got)
	}
}

func TestParsePacePack42(t *testing.T) {
	// d: addr/cellcount; 2 cells; 2 temps; current -100 (10 мА);
	// voltage 5197 мВ; remain 10000; full 31400; cycles 7; design 31400.
	info := []byte{
		0x00, 0x01, 0x02,
		0x0C, 0xE4, 0x0C, 0xE4,
		0x02, 0x0B, 0xB8, 0x0B, 0xB8,
		0xFF, 0x9C,
		0x14, 0x4D,
		0x27, 0x10,
		0x00,
		0x7A, 0xA8,
		0x00, 0x07,
		0x7A, 0xA8,
	}
	r, err := parsePacePack42(info)
	if err != nil {
		t.Fatal(err)
	}
	if r.CellCount != 2 || r.TempsDC[0] != 269 {
		t.Fatalf("base: %+v", r)
	}
	if r.CurrentDA != 100 || r.TotalCV != 519 || r.PortCV != 519 {
		t.Fatalf("u/i: %+v", r)
	}
	if r.RemainingMAh != 100000 || r.CapMAh != 314000 || r.RatedMAh != 314000 {
		t.Fatalf("capacity: %+v", r)
	}
	if r.SocDP != 318 || r.SohDP != 1000 || r.Cycles != 7 {
		t.Fatalf("soc/soh: %+v", r)
	}
}

func TestParsePylonPack42(t *testing.T) {
	raw, err := hex.DecodeString("0002100CAD0CA80CA90CA80CA90CA90CA80CA90CAA0CAD0CA90CA60CAC0CAA0CA60CAB050BAF0B880B920B940B890000CAB530F2027AA80000E3F7")
	if err != nil {
		t.Fatal(err)
	}
	r, err := parsePylonPack42(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.CellCount != 16 || r.TempCount != 5 {
		t.Fatalf("cells/temps: %+v", r)
	}
	if r.CurrentDA != 0 {
		t.Fatalf("current: %d", r.CurrentDA)
	}
	if r.TotalCV < 5000 || r.TotalCV > 5300 {
		t.Fatalf("voltage: %d", r.TotalCV)
	}
	if r.CapMAh != 314000 {
		t.Fatalf("cap: %d", r.CapMAh)
	}
}

func TestApplyPacePack44(t *testing.T) {
	info := []byte{
		0x00, 0x01, 0x02, // dataflag/addr/cells
		0x02, 0x00, // cell0 above upper; cell1 normal
		0x06, // temp count
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, // charge/total/discharge warn
		0x00, 0x00, // protect1/2
		0x06,       // instructions: CFET+DFET ON
		0x00,       // control
		0x00,       // fault
		0x00, 0x00, // balance1/2
		0x00, 0x00, // warn1/2
	}
	var tel bmscontract.Telemetry
	applyPacePack44(&tel, info)
	if tel.Alarm[0]&0x01 == 0 { // cell 1 above -> HVwarn
		t.Fatal("нет per-cell above-upper warn")
	}
	if tel.Flags&(bmscontract.FlagChargeMOS|bmscontract.FlagDischargeMOS) != (bmscontract.FlagChargeMOS | bmscontract.FlagDischargeMOS) {
		t.Fatalf("flags = %#x", tel.Flags)
	}
}

func TestApplyPacePack44TempAndFault(t *testing.T) {
	info := []byte{
		0x00, 0x01, 0x01, // one cell
		0x00,                               // cell normal
		0x06,                               // temp count
		0x00, 0x00, 0x02, 0x00, 0x00, 0x00, // temp 3 above
		0x00, 0x00, 0x00,
		0x00, 0x00,
		0x00,
		0x00,
		0x01, // Fault: charge MOS fault
		0x00, 0x00,
		0x00, 0x00,
	}
	var tel bmscontract.Telemetry
	applyPacePack44(&tel, info)
	if tel.Alarm[9]&0x01 == 0 { // 64 + 2*4 = 72 -> byte9 bit0
		t.Fatal("нет temp above-upper warn")
	}
	if tel.Alarm[15]&0x01 == 0 { // Fault bit0 -> 120 -> byte15 bit0
		t.Fatal("нет Fault bit0")
	}
}

func TestPylonBaseSN(t *testing.T) {
	if got := pylonBaseSN("SN", 3); got != "SN[3]" {
		t.Fatalf("pylonBaseSN = %q", got)
	}
}
