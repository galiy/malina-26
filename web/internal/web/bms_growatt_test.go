package web

import (
	"testing"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

func TestBmsTypeGrowatt(t *testing.T) {
	if got := bmsTypeName(3); got != "Growatt-Vektor" {
		t.Fatalf("bmsTypeName(3) = %q", got)
	}
	tr := map[string]string{"bms.type.growatt": "Growatt (Vektor)"}
	if got := bmsTypeLabel(3, tr); got != "Growatt (Vektor)" {
		t.Fatalf("bmsTypeLabel(3) = %q", got)
	}
	if got := bmsTypeLabel(3, nil); got != "Growatt (Vektor)" {
		t.Fatalf("bmsTypeLabel(3,nil) = %q", got)
	}
}

func TestBmsTileGrowattWarning(t *testing.T) {
	var tel bmscontract.Telemetry
	tel.Alarm[0] = 1 // warning bit 0
	tile := buildBmsTile(nil, BmsInfo{TypeID: 3}, tel)
	if !tile.BmsFault {
		t.Fatal("warning Growatt не поднял BmsFault")
	}
	tel.Alarm[0] = 0
	if buildBmsTile(nil, BmsInfo{TypeID: 3}, tel).BmsFault {
		t.Fatal("без warning BmsFault не должен подниматься")
	}
}

func TestBmsTypesPACE(t *testing.T) {
	names := map[int]string{4: "PACE-RS232", 5: "PACE-MODBUS", 6: "PACE-RS485(AB)", 7: "PACE-PYLON"}
	labels := map[int]string{4: "PACE-RS232", 5: "PACE-MODBUS", 6: "PACE-RS485(AB)", 7: "PACE-PYLON"}
	for id, want := range names {
		if got := bmsTypeName(id); got != want {
			t.Fatalf("bmsTypeName(%d)=%q", id, got)
		}
		if got := bmsTypeLabel(id, nil); got != labels[id] {
			t.Fatalf("bmsTypeLabel(%d)=%q", id, got)
		}
	}
}

func TestBmsTilePACEFault(t *testing.T) {
	var tel bmscontract.Telemetry
	tel.CellCount = 16
	tel.CellsMV[0] = 3300
	tel.Alarm[13] = 1 // Protection bit 104
	tile := buildBmsTile(nil, BmsInfo{TypeID: 4}, tel)
	if !tile.BmsFault {
		t.Fatal("Protection не поднял BmsFault")
	}
}
