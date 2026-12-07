package main

// PACE-PYLON — PACE ASCII VER 0x20, хост 0x12, N батарей 2..N+1.
// ТЗ: review/pace-p16s200a/tz-pace-pylon-20261207.md.

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/galiy/malina-26/daemons/lib/bmscontract"
)

type pacePYLONBMS struct{}

func (pacePYLONBMS) TypeID() uint8  { return typePacePYLON }
func (pacePYLONBMS) Name() string   { return "PACE-PYLON" }
func (pacePYLONBMS) Framing() uint8 { return framingNative }
func (pacePYLONBMS) Speeds() []int  { return []int{9600} }

func (pacePYLONBMS) SupportsTCP() bool { return false }

func (pacePYLONBMS) MissThreshold() int { return 3 }
func (pacePYLONBMS) MaxAddr() int       { return 15 }
func (pacePYLONBMS) MinAddr() int       { return 2 }

func (pacePYLONBMS) Probe(t Transport, candidates []int) (probeResult, error) {
	if len(candidates) == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	// Рескан одного кандидата-дырки.
	if len(candidates) == 1 && candidates[0] != 0x12 {
		adr := candidates[0]
		if adr < 2 || adr > 15 {
			return probeResult{Kind: probeNoAnswer}, nil
		}
		f, err := paceReq(t, 0x20, adr, 0x42, []byte{byte(adr)}, 200*time.Millisecond)
		if err != nil || f.RTN != 0 {
			return probeResult{Kind: probeNoAnswer}, nil
		}
		if _, err := parsePylonPack42(f.Info); err != nil {
			return probeResult{Kind: probeNotMine}, nil
		}
		return probeResult{Kind: probeFound, Slots: []probeSlot{{Addr: adr, Base: pylonBase(t, adr)}}}, nil
	}
	count := pylonHostCount(t)
	if count == 0 {
		return probeResult{Kind: probeNoAnswer}, nil
	}
	sn := pylonMasterSN(t)
	slots := make([]probeSlot, 0, count)
	for i := 0; i < count; i++ {
		adr := 2 + i
		fp, err := paceReq(t, 0x20, adr, 0x42, []byte{byte(adr)}, 200*time.Millisecond)
		if err != nil || fp.RTN != 0 {
			continue
		}
		if _, err := parsePylonPack42(fp.Info); err != nil {
			continue
		}
		base := pylonBaseSN(sn, adr)
		if sn == "" {
			base = fmt.Sprintf("PYLON-%s-%d", sourceName(t), adr)
		}
		slots = append(slots, probeSlot{Addr: adr, Base: base})
	}
	if len(slots) == 0 {
		return probeResult{Kind: probeNotMine}, nil
	}
	return probeResult{Kind: probeFound, Slots: slots}, nil
}

// pylonHostCount — проверка PYLON-маркера: 0x60 на хост 0x12.
// Возвращает 0, если это не PYLON/нет ответа.
func pylonHostCount(t Transport) int {
	f, err := paceReq(t, 0x20, 0x12, 0x60, nil, 200*time.Millisecond)
	if err != nil || f.RTN != 0 || len(f.Info) < 33 {
		return 0
	}
	n := int(f.Info[32])
	if n < 1 || n > 14 {
		return 0
	}
	return n
}

// pylonMasterSN — 0x93 возвращает SN мастера для всех пакетов.
func pylonMasterSN(t Transport) string {
	f, err := paceReq(t, 0x20, 2, 0x93, []byte{0x02}, 200*time.Millisecond)
	if err != nil || f.RTN != 0 || len(f.Info) < 17 {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(f.Info[1:17]), "\x00"))
}

func pylonBaseSN(sn string, adr int) string {
	if sn != "" {
		return fmt.Sprintf("%s[%d]", sn, adr)
	}
	return ""
}

func pylonBase(t Transport, adr int) string {
	if sn := pylonMasterSN(t); sn != "" {
		return pylonBaseSN(sn, adr)
	}
	return fmt.Sprintf("PYLON-%s-%d", sourceName(t), adr)
}

func (pacePYLONBMS) Poll(t Transport, addr int) (bmscontract.Telemetry, error) {
	var zero bmscontract.Telemetry
	if addr < 2 || addr > 15 {
		return zero, fmt.Errorf("pace-pylon: адрес %d", addr)
	}
	f, err := paceReq(t, 0x20, addr, 0x42, []byte{byte(addr)}, defTimeout(t))
	if err != nil || f.RTN != 0 {
		return zero, fmt.Errorf("pace-pylon: 0x42: %w rtn=%d", err, f.RTN)
	}
	r, err := parsePylonPack42(f.Info)
	if err != nil {
		return zero, err
	}
	if r.RatedMAh == 0 { // design в 0x42 нет — берём системный SOH из 0x61
		r.SohDP = pylonCachedSOH(t, addr)
	}
	if pacePackGap > 0 {
		time.Sleep(pacePackGap)
	}
	if s, err := paceReq(t, 0x20, addr, 0x44, []byte{byte(addr)}, defTimeout(t)); err == nil && s.RTN == 0 {
		applyPacePack44(&r, s.Info)
	}
	if r.Mode == 0 {
		r.Mode = modeFromCurrent(r.CurrentDA)
	}
	if pacePackGap > 0 {
		time.Sleep(pacePackGap) // пауза между батареями PYLON
	}
	return r, nil
}

const pylonSohTTL = time.Hour

type pylonSohEntry struct {
	dp      uint16
	expires time.Time
}

var (
	pylonSohMu    sync.Mutex
	pylonSohCache = map[string]pylonSohEntry{}
)

// pylonCachedSOH — системный SOH из 0x61, кэш на час на каждую BMS.
// В Probe не вызывается.
func pylonCachedSOH(t Transport, adr int) uint16 {
	key := fmt.Sprintf("%s#%d", sourceName(t), adr)
	now := time.Now()
	pylonSohMu.Lock()
	e, ok := pylonSohCache[key]
	pylonSohMu.Unlock()
	if ok && now.Before(e.expires) {
		return e.dp
	}
	dp := pylonReadSystemSOH(t)
	pylonSohMu.Lock()
	pylonSohCache[key] = pylonSohEntry{dp: dp, expires: now.Add(pylonSohTTL)}
	pylonSohMu.Unlock()
	return dp
}

func pylonReadSystemSOH(t Transport) uint16 {
	f, err := paceReq(t, 0x20, 0x12, 0x61, nil, defTimeout(t))
	if err != nil || f.RTN != 0 || len(f.Info) < 11 {
		return 0
	}
	// 0x61: V(2), I(2), SOC(1), cycles avg(2), cycles max(2),
	// SOH avg(1), SOH min(1).
	return uint16(f.Info[9]) * 10
}

// parsePylonPack42 — per-pack PYLON: ток 0.1 А, напряжение 0.001 В.
func parsePylonPack42(p []byte) (bmscontract.Telemetry, error) {
	var r bmscontract.Telemetry
	if len(p) < 4 {
		return r, fmt.Errorf("pylon 0x42: коротко %d", len(p))
	}
	n := int(p[2])
	if n < 1 || n > bmscontract.MaxCells {
		return r, fmt.Errorf("pylon 0x42: ячеек %d", n)
	}
	r.CellCount = uint8(n)
	o := 3
	cellSum := 0
	for i := 0; i < n; i++ {
		if o+2 > len(p) {
			return r, fmt.Errorf("pylon 0x42: нет ячеек")
		}
		r.CellsMV[i] = u16be(p, o)
		cellSum += int(r.CellsMV[i])
		o += 2
	}
	if o >= len(p) {
		return r, fmt.Errorf("pylon 0x42: нет temp_count")
	}
	tn := int(p[o])
	o++
	if tn > bmscontract.MaxTemps {
		tn = bmscontract.MaxTemps
	}
	r.TempCount = uint8(tn)
	for i := 0; i < tn; i++ {
		if o+2 > len(p) {
			return r, fmt.Errorf("pylon 0x42: нет температур")
		}
		r.TempsDC[i] = int16(u16be(p, o)) - 2731
		o += 2
	}
	if o+11 > len(p) { // current, voltage, remain, custom, full, cycles
		return r, fmt.Errorf("pylon 0x42: нет телеметрии")
	}
	r.CurrentDA = -int32(int16(u16be(p, o))) * 10 // 0.1 А → 0.01 А
	o += 2
	voltMV := int(u16be(p, o))
	o += 2
	if voltMV < 1000 || (cellSum > 0 && absInt(voltMV-cellSum) > cellSum/4) {
		voltMV = cellSum
	}
	r.TotalCV = uint16(voltMV / 10)
	r.PortCV = r.TotalCV

	rem := u16be(p, o)
	o += 2
	o++ // custom
	full := u16be(p, o)
	o += 2
	cyc := u16be(p, o)
	o += 2
	// Реальный PYLON 0x42 — 57 байт без design; в части прошивок design
	// может присутствовать двумя байтами. Не требуем его.
	design := uint16(0)
	if o+2 <= len(p) {
		design = u16be(p, o)
	}
	r.Cycles = cyc
	r.RemainingMAh = uint32(rem) * 10
	r.CapMAh = uint32(full) * 10
	if design > 0 {
		r.RatedMAh = uint32(design) * 10
	}
	if full > 0 {
		r.SocDP = clampU16(uint32(rem)*1000/uint32(full), 0, 1000)
		if design > 0 {
			r.SohDP = clampU16(uint32(full)*1000/uint32(design), 0, 1000)
		}
	}
	u := float64(r.TotalCV) * 0.01
	i := float64(r.CurrentDA) * 0.01
	r.PowerW = int32(math.Round(u * i))
	return r, nil
}
