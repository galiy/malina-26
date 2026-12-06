package main

import (
	"encoding/binary"
	"net"
	"testing"
)

// growattEmu — Modbus RTU over TCP: 0x15×16, 0x71×16, 0x09×4.
func growattEmu(t *testing.T) (host string, port int, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 0, 256)
				tmp := make([]byte, 256)
				for {
					n, err := c.Read(tmp)
					if err != nil {
						return
					}
					buf = append(buf, tmp[:n]...)
					for len(buf) >= 8 {
						f := buf[:8]
						buf = buf[8:]
						addr := f[0]
						reg := binary.BigEndian.Uint16(f[2:4])
						qty := binary.BigEndian.Uint16(f[4:6])
						var resp []byte
						switch {
						case reg == 0x0015 && qty == 16:
							resp = modbusResp(addr, growattState())
						case reg == 0x0071 && qty == 16:
							resp = modbusResp(addr, growattCells())
						case reg == 0x0009 && qty == 4:
							resp = modbusResp(addr, []uint16{0, 0, 0, 0})
						default:
							resp = modbusExc(addr, 2)
						}
						if _, err := c.Write(resp); err != nil {
							return
						}
					}
				}
			}(c)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, func() { ln.Close() }
}

// TestGrowattE2E — обнаружение и один цикл опроса через TCP-эмулятор.
func TestGrowattE2E(t *testing.T) {
	old := growattGap
	growattGap = 0
	defer func() { growattGap = old }()

	host, port, stop := growattEmu(t)
	defer stop()

	tr, err := openTCP(host, port)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	o := &orchestrator{}
	bt, slots, _ := o.probeAll(tr, 0)
	if bt == nil || bt.TypeID() != typeGrowatt {
		t.Fatalf("probeAll: bt=%v", bt)
	}
	if len(slots) != 1 || slots[0].Addr != 1 {
		t.Fatalf("slots=%+v", slots)
	}

	tel, err := growattBMS{}.Poll(tr, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tel.CellCount != 16 || tel.CurrentDA != -140 || tel.SocDP != 1000 {
		t.Fatalf("poll: %+v", tel)
	}
}
