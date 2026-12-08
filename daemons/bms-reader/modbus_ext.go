package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const modbusFnReadInput = 0x04

// modbusReadBlockFn — Modbus RTU чтение блока с произвольной функцией
// (0x03 holding / 0x04 input). Возвращает qty 16-битных регистров.
// Используется новыми типами; Growatt остаётся на своём историческом helper.
func modbusReadBlockFn(t Transport, addr, fc, reg, qty int, to time.Duration) ([]uint16, error) {
	if qty <= 0 || qty > 125 {
		return nil, fmt.Errorf("modbus: qty %d", qty)
	}
	if f, ok := t.(interface{ DrainInput() }); ok {
		f.DrainInput()
	}
	if err := t.Write(modbusBuildReqFn(addr, fc, reg, qty)); err != nil {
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
			if acc[0] != byte(addr) || (acc[1] != byte(fc) && acc[1]&0x80 == 0) {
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

func modbusBuildReqFn(addr, fc, reg, qty int) []byte {
	b := []byte{byte(addr), byte(fc), byte(reg >> 8), byte(reg), byte(qty >> 8), byte(qty)}
	c := modbusCRC(b)
	return append(b, byte(c), byte(c>>8))
}

// modbusSNFromASCII — 20-байтное ASCII-поле из регистров (старший байт первым),
// как у PACE Modbus. Обрезает NUL/пробелы.
func modbusSNFromASCII(vals []uint16) string {
	b := make([]byte, 0, len(vals)*2)
	for _, v := range vals {
		b = append(b, byte(v>>8), byte(v))
	}
	for len(b) > 0 && (b[len(b)-1] == 0 || b[len(b)-1] == ' ') {
		b = b[:len(b)-1]
	}
	return string(b)
}
