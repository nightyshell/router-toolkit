# Разработка

## Окружение (любая Linux-машина, роутер не нужен для сборки)
* Go ≥ 1.24 (проверено на 1.27.3). `git`. Для тестов накопителей — `e2fsprogs` (mkfs.ext4, tune2fs), иначе тест пропускается.
* Опционально `qemu-user` (`qemu-aarch64`, `qemu-mipsel`) — запуск кросс-бинарников без роутера.

```sh
go test ./...
./scripts/build.sh                    # все архитектуры
./scripts/build.sh mipselsf-k3.4      # одна
TAGS="no_warp no_remote" ./scripts/build.sh aarch64-k3.10   # без модулей
qemu-mipsel artifacts/mipselsf-k3.4/rtk modules
```

## Продолжить разработку на другом роутере
1. На роутере: Entware (`opkg disk <накопитель>:/ https://bin.entware.net/<arch>/installer/<arch>-installer.tar.gz`) и SSH.
2. Узнать архитектуру: `opkg print-architecture` (`aarch64-3.10_kn` / `mipsel-3.4_kn` / `mips-3.4_kn`).
3. На ПК: `git clone`, `./scripts/build.sh <entware-arch>`, затем
   `scp -P 222 artifacts/<arch>/rtk root@192.168.1.1:/opt/bin/rtk` (или `cat rtk | ssh ... 'cat > /opt/bin/rtk'`, если нет sftp).
4. `scp packaging/rtk.conf.example ...:/opt/etc/rtk/rtk.conf`, `rtk router probe`, `rtk storage diag`, `rtk bot run`.
5. Результаты `router probe` на новой прошивке — в таблицу `docs/BOT.md`.

## Добавить архитектуру
1. Найти имя репозитория Entware (`https://bin.entware.net/` — каталоги `aarch64-k3.10`, `mipselsf-k3.4`, `mipssf-k3.4`, `armv7sf-k3.2`, `x64-k3.2` …)
   и строку `opkg print-architecture` на устройстве.
2. Сопоставить с GOARCH/переменными Go (`go tool dist list`), например:
   | Entware | GOARCH | env |
   |---|---|---|
   | aarch64-k3.10 | arm64 | — |
   | mipselsf-k3.4 | mipsle | GOMIPS=softfloat |
   | mipssf-k3.4 | mips | GOMIPS=softfloat |
   | armv7sf-k3.2 | arm | GOARM=7 (для softfloat-ядер без VFP — GOARM=5) |
   | x64-k3.2 | amd64 | — |
   Проверить требования Go к ядру (go.dev/wiki/MinimumRequirements, сейчас ≥3.2).
3. Добавить строку в `TARGETS` в `scripts/build.sh`.
4. Добавить `case` в `scripts/install.sh` (строка print-architecture → имя ассета) и в `scripts/build-ipk.sh` (Architecture пакета).
5. Если модулю нужны внешние бинарники по архитектуре (например wgcf) — дополнить switch в `internal/warp/warp.go`.
6. `./scripts/build.sh <новая>`, запуск под qemu (`qemu-<arch> rtk version`), затем на устройстве.

## Добавить модуль
```go
// cmd/rtk/mod_x.go
//go:build !no_x
package main
type xMod struct{}
func init() { core.Register(xMod{}) }
func (xMod) Name() string { return "x" }
func (xMod) Start(ctx context.Context, env *core.Env) error { return nil } // фоновая часть в daemon
func (xMod) Commands() []core.Command {
	return []core.Command{{Name: "hello", Help: "пример", TG: true, Menu: "🧪 Пример",
		Run: func(ctx context.Context, env *core.Env, a []string) error { fmt.Fprintln(env.Out, "hi"); return nil }}}
}
```
Правила: писать в `env.Out`; спрашивать только через `env.UI.Choose/Confirm` (одинаково для CLI и бота);
разрушительное — `Admin: true` и/или `env.UI.Confirm` с именем объекта; без новых внешних Go-зависимостей
без обсуждения (каждая — это размер и RAM на роутере).

## Релиз
`./scripts/release.sh aarch64-k3.10 mipselsf-k3.4` → `release/` (gz + SHA256SUMS + install.sh + init/hook/конфиг), затем
`./scripts/build-ipk.sh <версия> aarch64-k3.10 mipselsf-k3.4` (.ipk), `./scripts/sums.sh` (SHA256SUMS на все файлы — запускать последним), затем `./scripts/sums.sh` (SHA256SUMS на все файлы) и `RTK_REPO=nightyshell/router-toolkit installer-fork/make-installer.sh`
(установщики Entware + rtk в `installer-fork/out-installer/`). В `SHA256SUMS` попадают все файлы релиза (бинарники, .ipk, S99rtk, хук, пример конфига, установщики).
Публикация тестовой сборки: `gh release create vX.Y.Z-dev --prerelease release/* installer-fork/out-installer/*`. Стабильная версия для канала `main` публикуется без `--prerelease`.
Репозиторий: https://github.com/nightyshell/router-toolkit (модуль Go `github.com/nightyshell/router-toolkit`).
`install.sh` берёт новейший релиз выбранного канала через GitHub API (`RTK_CHANNEL=main|dev`; без переменной — сохранённый канал или `main`; пока стабильных релизов нет, `main` получает новейший предрелиз),
запасной путь — страница `/releases`; закрепить версию можно `RTK_VERSION=<тег>`. Проверка без установки: `RTK_DRY_RUN=1`.


## Что проверено на реальном железе (Cudy WBR3000UAX, KeenOS 5.1.10, 2026-12-03)

`rtk router probe` (v0.1.1-dev): все 15 эндпоинтов работают.

* Журнал: рабочий способ — `POST /rci/show/log` с `{"once":true,"max-lines":N}`. `router log 20` вывел журнал. Простой GET `/rci/show/log` не работает (фоновый процесс; в журнале роутера была ошибка `not found: "show/log"` от предыдущего GET).
* Компоненты: рабочий способ — `POST /rci/components/list` и опрос GET, пока в ответе есть `continued: true` (тело 67758 байт). В `rtk` этот способ первый, остальные запасные. Компактный вывод (без `script[]`) добавлен в 0.1.2-dev и на железе проверен.
* Накопители: `storage diag` видит `/dev/sda1` (tfat, 3,7 ГиБ).
* WAN (v0.1.3-dev): живой WAN — `WifiMaster1/WifiStation0` (192.168.1.38 ← 192.168.1.1). 0.1.2-dev ошибочно выбирал down `GigabitEthernet0/Vlan2` (ISP) из-за `defaultgw`+`priority`. Новый порядок: `show/internet/status.gateway.interface` (главный источник; `gateway.address` — next-hop, не адрес WAN) → `show/wans` `wan.id`/`wan.ip` (ответ может быть экранированной JSON-строкой) → default `0.0.0.0/0` из `show/ip/route` → ранжирование `show/interface` (живой с адресом всегда выше down). Linux-имя: `system-name` или совпадение IPv4, иначе `Linux: ?`. Юнит-тесты покрывают реальные JSON с железа и сценарий ISP down vs WifiStation up. **Проверено на железе (v0.1.3-dev, 2026-12-03): `rtk router wan --debug` → `WifiMaster1/WifiStation0`, Linux `apcli1`, 192.168.1.38.**

## Проверено на железе: v0.1.4-dev (2026-12-09)
`rtk setup` прошёл целиком: Telegram доступен через `iface:apcli1`, `getMe` OK (@MegaRouterBot), ID владельца введён, привязка по коду OK, конфиг с правами 600,
`S99rtk` включён, демон опрашивает Telegram, приветствие отправлено, `/status` в боте работает, меню и «белый или серый IP» работают.

Найдены и исправлены в v0.1.5-dev (**проверено на железе, см. ниже**):
* первый ответ «д» в setup отклонялся — ввод теперь нормализуется (BOM, `\r`, управляющие, ANSI escape), stdin терминала очищается до первого вопроса;
* имя роутера записалось как «ТуцNew router 1» — символы Backspace/DEL (0x08/0x7f) удаляют предыдущую руну, невалидный UTF-8 и управляющие убираются, имя показывается и подтверждается;
* подписи кнопок были обрезаны по байтам (рваный UTF-8) и содержали справку/`[cli-doc]` — отдельные короткие подписи, обрезка по рунам;
* шаблонные кнопки `open <app> …`/`close <app>` — мастера с кнопками;
* каждое нажатие слало новое сообщение — теперь редактируется то же сообщение; длинные ответы постранично ◀ ▶.

## Проверено на железе: v0.1.5-dev (2026-12-09)
Подтверждено владельцем: обновление через `S99rtk stop` / `cp` / `S99rtk start` прошло; переименование роутера работает (имя «New router 1»);
подписи кнопок короткие и правильные; навигация редактирует то же сообщение; пагинация ◀ 1/72 ▶ работает. Статус: **verified**.

Найдено на v0.1.5-dev и исправлено в v0.1.6-dev (на железе ещё не проверено): на каждый текст создавалось новое меню; под полем ввода висела старая reply-клавиатура
прежнего бота; ответы RCI показывались «сырыми»; в «Сохранить конфигурацию» попадали ANSI-последовательности; кнопка «Сырой ответ RCI» сразу выдавала ошибку;
«Включить/выключить интерфейс» и «Установить/Удалить пакет» требовали аргумент и показывали `[cli-doc]`; сборка `-tags no_tgbot` не собиралась (`readyFile`).
Подробности — docs/BOT.md, раздел «Изменения v0.1.6-dev».

v0.1.7-dev — отладка вживую на роутере пользователя (SSH): туннели (OpenSSH вместо dbclient, serveo, cloudflared http2 +
ожидание готовности + проверка снаружи + сторожок в демоне, `rtk remote tunnel-test`), форматтеры по реальным
ответам RCI (обезличенные образцы — internal/render/testdata/keenos-5.1.10), пароль Wi-Fi из RCI, переименование
устройства без дублей. v0.1.8-dev — прокси с ключом для веб-интерфейсов через туннель (причина 403 — security level), проверка адреса своим DNS.
Подробности — docs/BOT.md «Изменения v0.1.7-dev», docs/ARCHITECTURE.md §8.

## Обновление rtk на роутере, когда демон запущен через S99rtk
`S99rtk stop|restart` вызывает `killall rtk` (rc.func Entware: https://github.com/Entware/rtndev/blob/master/entware-opt/files/rc.func), то есть
останавливает **все** процессы `rtk`, включая другой запущенный `rtk setup`/`rtk bot run`. Если других `rtk` нет, это нормально. Порядок:
```
cd /opt/tmp
gunzip -c rtk-aarch64-k3.10.gz > rtk && chmod +x rtk
./rtk version                                   # проверить, что новый бинарник запускается, до замены
/opt/etc/init.d/S99rtk stop                     # killall rtk
cp rtk /opt/bin/rtk                             # демон уже остановлен, файл свободен
/opt/etc/init.d/S99rtk start
/opt/etc/init.d/S99rtk check
rtk setup --status
```
Конфиг `/opt/etc/rtk/rtk.conf` при обновлении не трогается. Если `S99rtk` нет, остановить демон можно по pid из `/proc/*/cmdline` (только `rtk daemon`).
