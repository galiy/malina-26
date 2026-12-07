package main

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/galiy/malina-26/daemons/lib/transport"
)

// Коды framing (arch §8): как говорить с источником.
const (
	framingNative uint8 = 0 // нативный протокол (напр. PACE/ANT)
	framingMRTU   uint8 = 1 // MODBUS-RTU (CRC)
	framingMTCP   uint8 = 2 // MODBUS-TCP (MBAP)
)

var errTimeout = errors.New("bms: таймаут чтения")

// Transport — источник с байтовым вводом/выводом и таймаутом чтения.
// Read возвращает доступную пачку (0 < n <= len(p)); заполнение всего буфера
// не гарантируется — вызывающий обязан накапливать (readAntFrame/readPace).
// Не знает, serial это или TCP (arch §2/§5).
type Transport interface {
	Read(p []byte) (int, error)
	Write(p []byte) error
	SetReadTimeout(d time.Duration)
	Close() error
}

// --- serial ---

// serialPort — минимальный интерфейс Port для тестов (реальный — *transport.Port).
type serialPort interface {
	Read([]byte, time.Time) (int, error)
	WriteAll([]byte) error
	Close()
}

// ioTimeout — таймаут ожидания ответа по скорости порта (arch §10).
// 9600–19199 → 700 мс, 19200–57599 → 500 мс, ≥57600 → 200 мс; ниже 9600 —
// пропорционально 700 мс (и всегда больше 700). Неизвестная скорость (TCP) —
// 500 мс. Меньше 200 мс не бывает ни в одной ветке.
func ioTimeout(baud int) time.Duration {
	switch {
	case baud <= 0:
		return 500 * time.Millisecond
	case baud < 9600:
		return 700 * time.Millisecond * time.Duration(9600) / time.Duration(baud)
	case baud < 19200:
		return 700 * time.Millisecond
	case baud < 57600:
		return 500 * time.Millisecond
	default:
		return 200 * time.Millisecond
	}
}

type serialTransport struct {
	p    serialPort
	to   time.Duration
	def  time.Duration // штатный таймаут для этой скорости (не меняется SetReadTimeout)
	baud int
}

func openSerial(path string, baud int) (Transport, error) {
	p, err := transport.Open(path)
	if err != nil {
		return nil, err
	}
	if err := p.SetBaud(baud); err != nil {
		p.Close()
		return nil, err
	}
	p.Flush()
	d := ioTimeout(baud)
	return &serialTransport{p: p, to: d, def: d, baud: baud}, nil
}

func (t *serialTransport) SetReadTimeout(d time.Duration) { t.to = d }
func (t *serialTransport) Baud() int                      { return t.baud }

// DefaultTimeout — штатный таймаут опроса для этой скорости.
func (t *serialTransport) DefaultTimeout() time.Duration { return t.def }

// Read читает доступную пачку байт одним syscall.Read (Port.Read).
// Дедлайн сохраняется; VMIN/VTIME и select — в lib/transport.
func (t *serialTransport) Read(p []byte) (int, error) {
	deadline := time.Now().Add(t.to)
	n, err := t.p.Read(p, deadline)
	if n > 0 {
		return n, nil
	}
	if err != nil {
		if errors.Is(err, transport.ErrTimeout) {
			return 0, errTimeout
		}
		return 0, err
	}
	return 0, errTimeout
}

func (t *serialTransport) Write(p []byte) error { return t.p.WriteAll(p) }
func (t *serialTransport) Close() error         { t.p.Close(); return nil }

// DrainInput — сброс входа для активных Modbus-типов (Growatt). Отдельный
// метод, чтобы не менять семантику AntBMS: он по-прежнему использует Flush.
func (t *serialTransport) DrainInput() { t.Flush() }

// SourceName — стабильное имя источника для BASE (docs/bms/growatt-vektor.md).
// Для serial — компактная часть by-path (устойчива к пересчёту ttyUSB0/1),
// иначе basename порта. Пусто, если транспорт не умеет путь (тесты).
func (t *serialTransport) SourceName() string {
	if p, ok := t.p.(interface{ Path() string }); ok {
		return serialSourceName(p.Path())
	}
	return ""
}

// serialSourceName возвращает by-path без префикса pci-...-usb-.
// Пример: pci-0000:09:00.3-usb-0:1.4.4.3:1.0-port0 → 0:1.4.4.3:1.0-port0.
func serialSourceName(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		links, _ := filepath.Glob("/dev/serial/by-path/*")
		for _, l := range links {
			tgt, err := filepath.EvalSymlinks(l)
			if err != nil || tgt != real {
				continue
			}
			return compactByPath(filepath.Base(l))
		}
	}
	return filepath.Base(path)
}

// compactByPath убирает префикс pci-...-usb- у by-path (для BASE).
func compactByPath(b string) string {
	if i := strings.Index(b, "-usb-"); i >= 0 {
		return b[i+len("-usb-"):]
	}
	return b
}

// Flush сбрасывает входной буфер порта. Для пассивного потока AntBMS
// применяется перед опросом: накопленный FIFO (до 640 КиБ) отбрасывается,
// публикуется свежий кадр, а не голова очереди.
func (t *serialTransport) Flush() {
	if p, ok := t.p.(interface{ Flush() }); ok {
		p.Flush()
	}
}

// --- TCP ---

type tcpTransport struct {
	c    net.Conn
	to   time.Duration
	name string
}

// DefaultTimeout — для TCP скорость неизвестна, оставляем 500 мс.
func (t *tcpTransport) DefaultTimeout() time.Duration { return 500 * time.Millisecond }

// SourceName — host:port для BASE (docs/bms/growatt-vektor.md).
func (t *tcpTransport) SourceName() string { return t.name }

func openTCP(host string, port int) (Transport, error) {
	if host == "" || port <= 0 {
		return nil, fmt.Errorf("bms: неверный адрес %s:%d", host, port)
	}
	// arch §10: одна попытка с небольшим таймаутом (500 мс — SYN на нагруженном Wi-Fi).
	name := net.JoinHostPort(host, fmt.Sprint(port))
	c, err := net.DialTimeout("tcp", name, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	return &tcpTransport{c: c, to: 500 * time.Millisecond, name: name}, nil
}

func (t *tcpTransport) SetReadTimeout(d time.Duration) { t.to = d }

// DrainInput дренирует уже принятые байты сокета коротким дедлайном. Нужен
// growattReadBlock: запоздавший ответ не должен стать ответом следующего
// запроса. Отдельное имя (не Flush), чтобы не включать дренаж у AntBMS на TCP.
func (t *tcpTransport) DrainInput() {
	_ = t.c.SetReadDeadline(time.Now().Add(time.Millisecond))
	var buf [256]byte
	for {
		n, err := t.c.Read(buf[:])
		if n <= 0 || err != nil {
			break
		}
	}
	_ = t.c.SetReadDeadline(time.Time{})
}

func (t *tcpTransport) Read(p []byte) (int, error) {
	_ = t.c.SetReadDeadline(time.Now().Add(t.to))
	n, err := t.c.Read(p)
	if n == 0 && err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return 0, errTimeout
		}
		return 0, err
	}
	return n, err
}

func (t *tcpTransport) Write(p []byte) error {
	_ = t.c.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	_, err := t.c.Write(p)
	return err
}

func (t *tcpTransport) Close() error { return t.c.Close() }

// openTransport открывает источник: serial по пути или TCP по host:port.
func openTransport(serialPath string, baud int, host string, port int) (Transport, error) {
	if serialPath != "" {
		return openSerial(serialPath, baud)
	}
	return openTCP(host, port)
}
