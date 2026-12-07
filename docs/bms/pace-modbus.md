# PACE-MODBUS (`typeId=5`)

Modbus RTU, RS485, **9600 8N1**, slave 1..15. Только чтение (мониторинг).

## Регистры

| Адрес | Поле |
|---|---|
| `0x0000` | ток, s16, 10 мА (разряд «−») |
| `0x0001` | напряжение, 10 мВ |
| `0x0002/3` | SOC/SOH, % |
| `0x0004/5/6` | остаток/FCC/design, 10 мА·ч |
| `0x0007` | циклы |
| `0x0009/0x000A/0x000B/0x000C` | Warning/Protection/Fault/Balance |
| `0x000F..0x001E` | 16 ячеек, мВ |
| `0x001F..0x0024` | температуры, 0.1 °C |
| `0x00A0..0x00A9` | Model/BMS SN (20 ASCII) |
| `0x00AA..0x00B3` | PACK SN (RW, не пишем) |

## Mapping/Alarm

Ток инвертируется в контракт (разряд +); напряжение/ёмкости ×10; SOC/SOH
×10. Alarm: Warning → 88..103, Protection → 104..119, Fault (0x000B bits 0..7)
→ 120..127, Balance → 136..151. Биты 0x000B 8..14 — status (SOC/discharge,
MOSFET on/off, limiter), не алармы; MOSFET-состояния идут в `flags`. `bms-proxy` отдаёт Warning+Protection
в Vektor `0x0022`.

## Поиск

Цепочка 1..15 (ADR2 только после ADR1, стоп на первом пропуске); rescan —
дырки + `Last+1`. BASE = Model SN (`0x00A0`), fallback порт+адрес.

См. также: `pace-rs485-modes.md` — режимы RS485 и переключение протокола.
