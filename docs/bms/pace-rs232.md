# PACE-RS232 (`typeId=4`)

Сервисный RS232, протокол `HS-PACE-232-BP_V2.2`, PACE ASCII `~...CHK\r`,
**9600 8N1**, ADR 1, один порт = одна BMS. Контракт — `docs/bms-reader.md` §1.

## Команды

- `0xC1` — модель/версия.
- `0xC2` — product info: BMS S/N (20 Б) + PACK S/N (20 Б). BASE = BMS S/N.
- `0x42` INFO `01` — телеметрия.
- `0x44` INFO `01` — тревоги.

## 0x42

`DATAFLAG+addr`, `cell_count`, cell_mv[], `temp_count`, temp_raw[] (K·10),
current (s16, 10 мА, разряд «−»), total_volt_mv, remain×10, custom,
full×10, cycle, design×10. SOC = remain/full, SOH = full/design.

## 0x44 и alarm

Ячейки по 1 Б — код (00 normal, 01 ниже, 02 выше, F0 прочее);
температуры так же. Хвост — 12 байт A.18: charge/total/discharge current
warn, protect1/2, instructions, control, fault, balance1/2, warn1/2.
Instructions bit1/2 → CFET/DFET; fault → Fault 120..127; protect1/2 →
104..119; warn1/2 → 88..103. Раскладка: 0..63 ячейки, 64..87 температуры.

## Probe/Poll

Probe: `0xC1` → `0xC2` → `0x42` (200 мс). Poll: `0x42`, пауза 100 мс,
`0x44`. Ток в контракт инвертируется (разряд +). RS232 — только serial.
