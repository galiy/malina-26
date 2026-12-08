# VOLTRONIC (`typeId=8`)

Voltronic LIB / BMS Modbus RS485. PACE RS485 mode `03`, 9600 8N1, Modbus RTU.
Официальный документ: `review/pace-p16s200a/protocols/voltronic/sources/`. Диапазон чтения — `0x0010..0x003F`.

## Регистры

| Адрес | Поле |
|---|---|
| `0x0010` | число ячеек |
| `0x0011..0x0024` | напряжения ячеек, 0.1 В |
| `0x0025` | число NTC |
| `0x0026..0x002F` | температуры, 0.1 K |
| `0x0030/0x0031` | charge/discharge current, 0.1 A |
| `0x0032` | напряжение пака, 0.1 В |
| `0x0033` | SOC, % |
| `0x0034/0x0035` | module total capacity, mAh |
| `0x0037..0x003C` | charge/discharge alarm/protect (0x003C — Discharge Protect 2, документированные биты) |
| `0x003E/0x003F` | design capacity, mAh |

## Маппинг

- Ток: `(discharge − charge) × 10` → контракт 0.01 А, разряд положительный.
- Ячейки: `0.1 В` (при значениях 20..60) либо уже мВ (1000..5000).
- Алармы: только документированные биты charge/discharge alarm/protect;
  `PRES`, `BoostNRDY`, `CANID` и reserved не считаются аварией.
- Температуры `0`/`0xFFFF` не публикуются.
- MOSFET-статуса в протоколе нет — `flags` не выставляются, web скрывает ключи.

## Детект

Modbus-блок `0x0010×48` с правдоподобными ячейками, напряжением и SOC.
Live-ответ использует **двухбайтовую Data Length в регистрах**, затем
`length×2` байт данных (не стандартный Modbus-ответ с одним байтом).
Адреса 1..16; база — `VOLTRONIC-<источник>-<адрес>`.
