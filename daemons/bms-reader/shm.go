package main

import (
	"bytes"
	"encoding/binary"
	"sync"
	"time"

	"github.com/galiy/malina-26/daemons/lib/shm"
)

// Раскладка shm-сегмента (arch §12/§14):
//   - Items: список устройств (метаданные), пишет оркестратор;
//   - Slots: телеметрия слота — бинарный контракт 107 Б, пишет пулер.
//
// Запись списка (item): [seqlock: state@0, seq@8][поля @16..].
const (
	shmMagic   uint32 = 0x424D5342 // "BSMB"
	shmVersion uint32 = 1
	itemSize          = 200
	idMax             = 50
	baseMax           = 50
	sourceMax         = 64
)

// Поля записи списка (смещения внутри item).
const (
	itOffID       = 16
	itOffBase     = itOffID + idMax         // 66
	itOffSource   = itOffBase + baseMax     // 116
	itOffTypeID   = itOffSource + sourceMax // 180
	itOffState    = itOffTypeID + 1         // 181
	itOffFraming  = itOffState + 1          // 182
	itOffGen      = itOffFraming + 2        // 184
	itOffLastSeen = itOffGen + 8            // 192
)

// listRecord — запись списка BMS (для shm и control/list).
type listRecord struct {
	ID       string
	Base     string
	Source   string
	TypeID   uint8 // 1=AntBMS-DSP, 2=EnBMS-RS485, 3=Growatt-Vektor (внутренний код типа)
	State    uint8 // 0=lost, 1=ok
	Framing  uint8 // 0=native, 1=m-rtu, 2=m-tcp
	Gen      uint64
	LastSeen uint64
}

// bmsShm — обёртка сегмента: параллельные списки Item (метаданные) и Slot (107 Б).
//
// mu сериализует писателей (оркестратор и пулеры) на время alloc/release/publish.
// Без него старый пулер мог записать payload в слот, уже выданный новому
// устройству (проверка gen + запись должны быть атомарны относительно allocSlot).
type bmsShm struct {
	seg *shm.Segment
	mu  sync.Mutex
}

// releaseAll — освободить все занятые слоты (пустой список/пустой shm); нужно
// при переходе демона в «спящий» режим (enabled=false). Индекс слота — позиция в
// сегменте, а НЕ порядок в компактном срезе list().
func (s *bmsShm) releaseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < s.seg.Slots(); i++ {
		b := s.seg.Item(i).Bytes()
		if binary.LittleEndian.Uint32(b[0:4]) == 0 {
			continue
		}
		s.releaseLocked(i)
	}
}

func openShm() (*bmsShm, error) {
	seg, err := shm.Open(shmPath, bmsLayout())
	if err != nil {
		return nil, err
	}
	return &bmsShm{seg: seg}, nil
}

func (s *bmsShm) Close() { s.seg.Close() }

// list возвращает занятые записи списка (state != 0).
func (s *bmsShm) list() []listRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]listRecord, 0, s.seg.Slots())
	for i := 0; i < s.seg.Slots(); i++ {
		b := s.seg.Item(i).Bytes()
		if binary.LittleEndian.Uint32(b[0:4]) == 0 {
			continue
		}
		out = append(out, decodeItem(b))
	}
	return out
}

// publishList публикует запись списка в item i.
func (s *bmsShm) publishList(i int, r listRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seg.Item(i).Publish(func(b []byte) { encodeItem(b, r) })
}

// allocSlot готовит item+slot i под устройство (gen).
func (s *bmsShm) allocSlot(i int, gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seg.Item(i).Clear()
	s.seg.Slot(i).PrepareGen(gen)
}

// touchLastSeen обновляет только поле last_seen записи списка. Пишет пулер
// сразу после успешного опроса, поэтому свежесть не зависит от очереди событий
// и занятости цикла оркестратора. Остальные поля не трогаются (Publish меняет
// лишь указанные байты под seqlock).
func (s *bmsShm) touchLastSeen(i int, gen uint64, ts time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.seg.Item(i)
	b := it.Bytes()
	if binary.LittleEndian.Uint32(b[0:4]) != 1 { // слот не занят
		return false
	}
	if binary.LittleEndian.Uint64(b[itOffGen:itOffGen+8]) != gen { // чужая генерация
		return false
	}
	v := uint64(ts.Unix())
	it.Publish(func(x []byte) {
		binary.LittleEndian.PutUint64(x[itOffLastSeen:itOffLastSeen+8], v)
	})
	return true
}

// publishTelemetry публикует 107-Б payload в slot i, только если gen совпал.
// Возвращает false, если слот уже переиспользован другим устройством.
func (s *bmsShm) publishTelemetry(i int, gen uint64, payload []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seg.Slot(i).Gen() != gen {
		return false
	}
	s.seg.Slot(i).Publish(payload)
	return true
}

// release освобождает item и slot i.
func (s *bmsShm) release(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLocked(i)
}

func (s *bmsShm) releaseLocked(i int) {
	s.seg.Item(i).Release()
	s.seg.Slot(i).Release()
	s.seg.Slot(i).ClearGen()
}

// bmsLayout — раскладка сегмента: список + до maxDevices телеметрийных слотов.
func bmsLayout() shm.Layout {
	return shm.Layout{
		Slots:    maxDevices,
		ItemSize: itemSize,
		// Ёмкость слота кратна 8: на ARM (GOARM=7) lib/shm использует 64-битные
		// atomic по смещению слота, невыровненный stride даёт panicUnaligned.
		// Полезная нагрузка — bmscontract.Size (107 Б), хвост до 112 не значим.
		SlotData: 112,
		Magic:    shmMagic,
		Version:  shmVersion,
	}
}

// encodeItem заполняет поля записи списка (seqlock-поля не трогает).
func encodeItem(b []byte, r listRecord) {
	if len(b) < itemSize {
		return
	}
	for i := itOffID; i < itemSize; i++ {
		b[i] = 0
	}
	putStr(b[itOffID:itOffID+idMax], r.ID)
	putStr(b[itOffBase:itOffBase+baseMax], r.Base)
	putStr(b[itOffSource:itOffSource+sourceMax], r.Source)
	b[itOffTypeID] = r.TypeID
	b[itOffState] = r.State
	b[itOffFraming] = r.Framing
	binary.LittleEndian.PutUint64(b[itOffGen:], r.Gen)
	binary.LittleEndian.PutUint64(b[itOffLastSeen:], r.LastSeen)
}

// decodeItem читает запись списка.
func decodeItem(b []byte) listRecord {
	var r listRecord
	if len(b) < itemSize {
		return r
	}
	r.ID = getStr(b[itOffID : itOffID+idMax])
	r.Base = getStr(b[itOffBase : itOffBase+baseMax])
	r.Source = getStr(b[itOffSource : itOffSource+sourceMax])
	r.TypeID = b[itOffTypeID]
	r.State = b[itOffState]
	r.Framing = b[itOffFraming]
	r.Gen = binary.LittleEndian.Uint64(b[itOffGen:])
	r.LastSeen = binary.LittleEndian.Uint64(b[itOffLastSeen:])
	return r
}

func putStr(dst []byte, s string) {
	if len(s) > len(dst) {
		s = s[:len(dst)]
	}
	copy(dst, s)
}

func getStr(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}
