package main

// PACE-RS485(AB) — параллельная шина RS485A/B, PACE ASCII VER 0x25.
// ADR1 — мастер/источник; пакеты 1..15. ТЗ: tz-pace-rs485ab-20261207.md.

import (
	"fmt"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type paceRS485ABBMS struct{}

func (paceRS485ABBMS) TypeID() uint8  { return typePaceRS485AB }
func (paceRS485ABBMS) Name() string   { return "PACE-RS485(AB)" }
func (paceRS485ABBMS) Framing() uint8 { return framingNative }
func (paceRS485ABBMS) Speeds() []int  { return []int{9600} }

func (paceRS485ABBMS) SupportsTCP() bool { return false }

func (paceRS485ABBMS) MissThreshold() int { return 3 }
func (paceRS485ABBMS) MaxAddr() int       { return 15 }
func (paceRS485ABBMS) MinAddr() int       { return 1 }

// hasPaceMaster слушает мастер-кадры 0x90 (RTN-поле запроса = CID2).
func hasPaceMaster(t Transport) bool {
	t.SetReadTimeout(600 * time.Millisecond)
	deadline := time.Now().Add(600 * time.Millisecond)
	var acc []byte
	for time.Now().Before(deadline) {
		tmp := make([]byte, 256)
		n, err := t.Read(tmp)
		if n > 0 {
			acc = append(acc, tmp[:n]...)
			for {
				i := indexByte(acc, '\r')
				if i < 0 {
					break
				}
				f, perr := parsePace(acc[:i])
				acc = acc[i+1:]
				if perr == nil && f.RTN == 0x90 && f.ADR >= 1 && f.ADR <= 15 {
					return true
				}
			}
		}
		if err == errTimeout {
			return false
		}
		if err != nil {
			return false
		}
	}
	return false
}

// paceReqBus — запрос на шине A/B: без ожидания паузы мастера. При
// таймауте/битом кадре — две повторные попытки, каждая с таймаутом 100 мс.
func paceReqBus(t Transport, adr int, cid2 byte, info []byte, to time.Duration) (paceFrame, error) {
	const retryTimeout = 100 * time.Millisecond
	const retryPause = 100 * time.Millisecond
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(retryPause)
		}
		timeout := to
		if attempt > 0 {
			timeout = retryTimeout
		}
		f, err := paceReqBusOnce(t, adr, cid2, info, timeout)
		if err == nil {
			return f, nil
		}
		lastErr = err
	}
	return paceFrame{}, lastErr
}

func paceReqBusOnce(t Transport, adr int, cid2 byte, info []byte, to time.Duration) (paceFrame, error) {
	if d, ok := t.(interface{ DrainInput() }); ok {
		d.DrainInput()
	}
	if err := t.Write(buildPaceVer(0x25, adr, cid2, info)); err != nil {
		return paceFrame{}, err
	}
	t.SetReadTimeout(to)
	deadline := time.Now().Add(to)
	var acc []byte
	for time.Now().Before(deadline) {
		tmp := make([]byte, 256)
		n, err := t.Read(tmp)
		if n > 0 {
			acc = append(acc, tmp[:n]...)
			for {
				i := indexByte(acc, '\r')
				if i < 0 {
					break
				}
				f, perr := parsePace(acc[:i])
				acc = acc[i+1:]
				if perr != nil {
					continue
				}
				if f.RTN == 0x90 || f.ADR != adr {
					continue // мастер-кадр/чужой ответ
				}
				return f, nil
			}
		}
		if err == errTimeout {
			return paceFrame{}, errTimeout
		}
		if err != nil {
			return paceFrame{}, err
		}
	}
	return paceFrame{}, errTimeout
}

func (paceRS485ABBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if len(candidates) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	// AB отличается от PACE-MODBUS/PYLON только реальным мастер-трафиком
	// 0x90. Без него не угадываем: PACE-RS232/конфиг.
	if !hasPaceMaster(t) {
		return probeResult{Kind: probeNotMine}, nil
	}
	// Один кандидат-дырка: проверяем только его.
	if len(candidates) == 1 && candidates[0] != 1 {
		adr := candidates[0]
		if adr < 1 || adr > 15 {
			return probeResult{Kind: probeNoAnswer}, nil
		}
		f, err := paceReqBus(t, adr, 0xC1, nil, 200*time.Millisecond)
		if err != nil || f.RTN != 0 {
			return probeResult{Kind: probeNoAnswer}, nil
		}
		f, err = paceReqBus(t, adr, 0x42, []byte{byte(adr)}, 200*time.Millisecond)
		if err != nil || f.RTN != 0 {
			return probeResult{Kind: probeNoAnswer}, nil
		}
		r, err := parsePacePack42(f.Info)
		if err != nil || !pacePackPlausible(r) {
			return probeResult{Kind: probeNotMine}, nil
		}
		return probeResult{Kind: probeFound, Slots: []probeSlot{{Addr: adr, Base: pace485Base(t, adr)}}}, nil
	}
	if !containsAddr(candidates, 1) {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	var slots []probeSlot
	for _, adr := range candidates {
		if adr < 1 || adr > 15 {
			continue
		}
		f, err := paceReqBus(t, adr, 0xC1, nil, 200*time.Millisecond)
		if err != nil || f.RTN != 0 {
			break
		}
		f, err = paceReqBus(t, adr, 0x42, []byte{byte(adr)}, 200*time.Millisecond)
		if err != nil || f.RTN != 0 {
			break
		}
		r, err := parsePacePack42(f.Info)
		if err != nil || !pacePackPlausible(r) {
			break
		}
		slots = append(slots, probeSlot{Addr: adr, Base: pace485Base(t, adr)})
	}
	if len(slots) == 0 {
		return probeResult{Kind: probeNotMine}, nil
	}
	return probeResult{Kind: probeFound, Slots: slots}, nil
}

func pace485Base(t Transport, adr int) string {
	if f, err := paceReqBus(t, adr, 0xC2, nil, 200*time.Millisecond); err == nil && f.RTN == 0 {
		if sn := paceSN(f.Info); sn != "" {
			return sn
		}
	}
	return fmt.Sprintf("PACE-RS485AB-%s-%d", sourceName(t), adr)
}

func (paceRS485ABBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr < 1 || addr > 15 {
		return zero, fmt.Errorf("pace-rs485ab: адрес %d", addr)
	}
	f, err := paceReqBus(t, addr, 0x42, []byte{byte(addr)}, defTimeout(t))
	if err != nil || f.RTN != 0 {
		return zero, fmt.Errorf("pace-rs485ab: 0x42: %w rtn=%d", err, f.RTN)
	}
	r, err := parsePacePack42(f.Info)
	if err != nil {
		return zero, err
	}
	if pacePackGap > 0 {
		time.Sleep(pacePackGap)
	}
	if s, err := paceReqBus(t, addr, 0x44, []byte{byte(addr)}, defTimeout(t)); err == nil && s.RTN == 0 {
		applyPacePack44(&r, s.Info)
	}
	if r.Mode == 0 {
		r.Mode = modeFromCurrent(r.CurrentDA)
	}
	if pacePackGap > 0 {
		time.Sleep(pacePackGap) // пауза между BMS на общей шине
	}
	return r, nil
}
