# bms-reader — сбор телеметрии BMS

Демон ПАК «Малина»: собирает телеметрию BMS разных типов и публикует её в shm
(бинарный контракт 107 Б для web) и в raw-tsdb (через `tscontract`, `device_type=bms`).

- Архитектура (заморожена): `docs/bms-reader-arch.md`.
- Контракт/циклы: `docs/bms-reader.md` (§1 — контракт, §2 — probe, §3 — пулер).
- Типы: `docs/bms/README.md`, `docs/bms/<TYPE>.md`
  (`growatt-vektor.md` — Growatt/Vektor).
- План: `docs/bms-reader-plan.md`.
- ID = BASE (без `-NNNNN` и без реестра); несколько BMS могут иметь одинаковый ID —
  это принятый риск, уникальность BASE обеспечивает пользователь.

## Состав

| Файл | Назначение |
|---|---|
| `main.go` | запуск, обработка сигналов (SIGHUP→reload) |
| `config.go` | `bms-reader.json` / legacy `bms-gateways.json` (чтение) |
| `shm.go` | раскладка сегмента: список (Items) + телеметрия 107 Б (Slots) |
| `control.go` | control-сокет: `ping`/`list`/`reload` |
| `transport.go` | Transport: Serial (`lib/transport`) и TCP |
| `module.go` | интерфейс типа BMS (`Probe`/`Poll`/`Speeds`) |
| `antbms.go` | тип AntBMS-DSP (пассив, 19200, кадр 140 Б) |
| `enbms.go`, `pace.go` | тип EnBMS RS485 (PACE ASCII, ADR 0..15, SN `0xA4`) |
| `pace_rs232.go` | PACE-RS232 (typeId 4) |
| `pace_modbus.go` | PACE-MODBUS (typeId 5) |
| `pace_rs485ab.go` | PACE-RS485(AB) (typeId 6) |
| `pace_pylon.go` | PACE-PYLON (typeId 7) |
| `growatt.go` | тип Growatt-Vektor (Modbus RTU, 0x15×16 + 0x71×16, SN Bar Code) |
| `voltronic.go` | тип VOLTRONIC (Voltronic LIB, 2-байтовая длина ответа) |
| `se.go` | тип SCHNEIDER-ELECTRIC (SE, input registers 0x04, 19200) |
| `wow.go` | тип WOW (PACE-совместимая карта, TypeID 11) |
| `modbus_ext.go` | общий Modbus-хелпер для новых типов |
| `orchestrator.go` | пул источников, backoff/баны, рескан, пулеры |
| `base.go` | нормализация BASE/ID (ID = BASE, без суффикса) |
| `publish.go` | shm 107 Б + raw (`tscontract`/`stat`) |

## Запуск

```
make -C daemons/bms-reader arm      # ARMv7 (устройство)
make -C daemons/bms-reader host     # локально
go test ./daemons/bms-reader/...    # unit + e2e (TCP-эмулятор EnBMS)
```

Systemd: `bms-reader.service` → `malina-bms-reader.service`; `ExecReload` — SIGHUP
(перечитать `bms-reader.json` / legacy `bms-gateways.json`).

## Пути (устройство)

- shm: `/dev/shm/malina-bms-state`
- control: `/run/malina-bms/control.sock`
- конфиг: `/malina/etc/malina/bms-reader.json` (legacy `bms-gateways.json` — fallback)
- raw tsdb: `/run/malina-ts-raw/tsdb.sock`

Ограничения: только **чтение** BMS (RO); TCP-шлюзы — только по явной настройке.
