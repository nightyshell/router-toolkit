# AGENTS.md — для ИИ-агентов и разработчиков

**Начни с [docs/STATUS.md](docs/STATUS.md).**

> **EN summary.** `rtk` is a single static Go binary for routers running Entware (Keenetic and its clones):
> Telegram bot UI, storage diagnostics, opkg profiles, remote access through tunnels, debug SSH access.
> Build: `./scripts/build.sh aarch64-k3.10 mipselsf-k3.4`; tests: `go test ./...`. Router: BusyBox + Entware under `/opt`,
> live log `/tmp/rtk.log` (or `<USB mount>/rtk-logs/rtk.log`), important events `/opt/var/log/rtk-events.log`, config `/opt/etc/rtk/rtk.conf` (secret — never print it). **Hard rules** are in the
> «Жёсткие правила» section below: never call `/rci/parse` or write config through RCI, no storage/format operations,
> reboots or deleting user files without the owner's explicit consent, never print tokens, never kill the tunnel you are
> connected through. Most users are in Russia: foreign tunnel services may be blocked on the client side.

## Цель и требования пользователя
* Одна утилита для роутера: всё делается из Telegram-бота кнопками, понятным языком; консоль — для продвинутых.
* Малые ресурсы: на `/opt` бывает свободно ~10 МБ, ОЗУ мало → без лишних зависимостей, без постоянно работающих тяжёлых процессов.
* Безопасность по умолчанию: опасное только с подтверждением, удалённый доступ и доступ для отладки закрыты, пока владелец не откроет.
* Работа из России: зарубежные сервисы часто недоступны; для них есть российские замены (CloudPub), а сообщения бота
  честно говорят, что не поднялось и почему.
* Агент-независимость: «🛠 Доступ для отладки» подходит любому помощнику — ИИ-агенту или человеку: он присылает публичный ключ,
  владелец добавляет его в боте и пересылает помощнику сообщение с адресами.

## Карта модулей
| Где | Что |
|---|---|
| `cmd/rtk/main.go`, `internal/core` | точка входа, реестр модулей (`core.Register`), команды CLI = кнопки бота |
| `cmd/rtk/mod_*.go` | модули: `bot`, `router`, `storage`, `pkg`, `net`, `remote`, `warp`, `sys`, `setup` (build-теги `no_<модуль>`) |
| `internal/menu` | разделы меню бота (блоки как в веб-интерфейсе KeeneticOS, подразделы, старые названия) |
| `cmd/rtk/debug.go` | модуль `debug`: доступ для отладки (сессия, срок, внешние адреса, уведомления о входах) |
| `internal/debugssh` | встроенный SSH-сервер (x/crypto/ssh: shell/exec, PTY, sftp, ssh -L), ключи, клиент pinggy TCP |
| `internal/tgbot`, `internal/tgapi` | Telegram-бот: меню, мастера, «живое» сообщение-панель, уведомления |
| `cmd/rtk/bot_hooks*.go` | связь бота с модулями (`tgbot.Hooks`) |
| `internal/keenetic` | чтение через RCI (`localhost:79/rci`, только GET/безопасные POST `show`), изменения через `ndmc` |
| `internal/tunnel`, `internal/remote`, `cmd/rtk/access*.go` | туннели (CloudPub, srv.us, loca.lt, bore.pub, pinggy, localhost.run, serveo, cloudflared), доступ к веб-интерфейсам |
| `internal/cloudpub` | клиент `clo` (CloudPub), токен 0600 |
| `internal/storage` | диагностика накопителей и мастер `doctor` (разрушительные шаги — только с подтверждением) |
| `internal/pkg`, `internal/deps` | opkg, ленивое скачивание внешних бинарников |
| `internal/warp` | профиль Cloudflare WARP |
| `packaging/` | `S99rtk` (init), `50-rtk-netfilter.sh` (хук ndm), `rtk.conf.example` |
| `scripts/` | `build.sh`, `release.sh`, `build-ipk.sh`, `sums.sh`, `install.sh` |
| `installer-fork/` | установщики Entware со встроенной установкой rtk |
| `docs/` | STATUS (текущее состояние), ARCHITECTURE, BOT (журнал изменений бота), DEVELOPMENT, SECURITY, STORAGE, SOURCES |

## Меню бота
Главное меню повторяет блоки веб-интерфейса KeeneticOS 5.x (порядок из его меню; названия — `internal/menu`):

| Блок | Пункты |
|---|---|
| 📊 Статус | **🖥 Системный монитор ›** (карточка: интернет и подключения со скоростью и трафиком, ЦП/ОЗУ, время работы, соединения, версия ОС, сегменты и SSID, порты, накопитель Entware · 📟 Сводка о роутере · Нагрузка и память · Процессы роутера · Важные события) · **📈 Монитор трафика ›** (топ устройств по скорости или по объёму, «Показать ещё», трафик интернет-подключений · 👥 Списки клиентов) · **📶 Монитор Wi-Fi ›** (по диапазонам: канал, полоса, клиенты, температура, SSID; клиенты по уровню сигнала, «Показать ещё» · 📶 Wi-Fi: сети, пароль, QR · Wi-Fi клиенты (список)) |
| 🌐 Интернет | Состояние интернета · Подключение к провайдеру · Какой WAN сейчас · ⚠️ Переподключить WAN · Белый или серый IP · Проверить Telegram · Подсети Telegram · Интерфейсы · 🔌 Включить / ⛔️ Выключить интерфейс · ⚠️ Получить профиль WARP |
| 📶 Мои сети и Wi-Fi | 👥 Списки клиентов (имена, доступ в интернет) · 📶 Wi-Fi: сети, пароль, QR, профиль iPhone · Список клиентов · Аренды DHCP |
| 🛡 Сетевые правила | NAT и проброс портов · UPnP-пробросы · Таблица маршрутов · **🔓 Удалённый доступ ›** (Веб-приложения · ⚠️ Открыть доступ · Закрыть доступ · Открытые доступы · 🇷🇺 CloudPub) |
| ⚙️ Управление | Модель и версии · Компоненты прошивки · Обновление прошивки · ⚠️ Перезагрузить роутер · ✏️ Имя роутера · **💾 Накопители и USB ›** (Диски и свободное место · Проверить флешку · Мастер: исправить флешку · USB-устройства) · **👤 Пользователи и доступ ›** (🛠 Доступ для отладки · 🔑 Ключи для отладки · 👑 Администраторы) · **🩺 Диагностика ›** (Полный журнал · Сырой ответ RCI · Что отвечает на роутере) |
| 🧩 Дополнительно | О программе rtk · 🔔 Уведомления · **📦 Приложения ›** (⭐ Популярные · 🔎 Найти и установить · 🗑 Удалить пакет · Наборы пакетов · Что можно обновить · Установленные пакеты · ⚠️ Обновить все пакеты) |

Соответствие веб-интерфейсу: Статус → «Статус» (Системный монитор), Интернет → «Интернет», Мои сети и Wi-Fi → «Мои сети и Wi-Fi»
(Списки клиентов), Сетевые правила → «Сетевые правила» (Переадресация портов, Маршрутизация, Доменное имя ≈ удалённый доступ),
Управление → «Управление» (Настройки системы, Накопители и устройства, Пользователи и доступ, Диагностика); «Entware и rtk» —
то, чего в веб-интерфейсе нет (OPKG там тоже в «Управлении», но у нас это пакеты Entware и сам rtk).
В каждом разделе внизу «◀️ Назад» (в блок или в главное меню) и «⬅️ Меню». Кнопки старых сообщений с прежними разделами
(«💾 Флешка», «⚙️ Обслуживание», «🛠 Для опытных») открывают новые («💾 Накопители и USB», «⚙️ Управление», «🩺 Диагностика»).

Сообщения вне меню (сессия отладки, открытый доступ, уведомления) всегда несут кнопку «🏠 Меню» (`nm:` — новое сообщение-меню).
**Инвариант:** такое сообщение «отдельное» (`Bot.markDetached`, `Hooks.IsDetached`): оно никогда не становится живым меню (`setPanel`), меню его не
удаляет (`liveMenu`, `adoptPanel`), чужие кнопки под ним отвечают новым сообщением; его правят только `Bot.EditDetached` (не чаще раза в 5 с, без копий).
Нарушение этого давало дубли «🛠 Доступ для отладки открыт» — не использовать `EditMessage`/`show` для фоновых правок.

Самообновление: `internal/selfupdate` (релиз выбранного канала → SHA256SUMS → место → `version` нового бинарника → `rtk.bak` жёсткой ссылкой → атомарная замена →
отдельный процесс `rtk-selfupdate.sh` перезапускает демон, ждёт ready-файл, при неудаче откатывает), CLI `rtk self-update`, экран «🔄 Обновить rtk»
(`internal/tgbot/update.go`), уведомление `release` (`internal/monitor`). Журнал перезапуска `/opt/tmp/rtk-selfupdate.log`.
Канал обновлений: `update.channel` в `rtk.conf`, по умолчанию `main` (только стабильные релизы; пока стабильных нет — новейший предрелиз), `dev` — предрелизы и релизы, новейшая версия. CLI: `rtk update channel [main|dev]`.


Новая команда для бота: `Menu: menu.<Раздел>` (см. `internal/menu`); особые пункты — `extraRows`/`preRows` в `internal/tgbot/nav.go`.

## Сборка и тесты
```sh
go test ./...                                          # юнит-тесты (роутер не нужен)
go vet ./...
VERSION=v0.1.25-dev ./scripts/build.sh aarch64-k3.10 mipselsf-k3.4   # artifacts/<arch>/rtk
TAGS="no_tgbot" ./scripts/build.sh aarch64-k3.10       # проверка сборки без модуля
```
Go ≥ 1.24, `CGO_ENABLED=0`, `-trimpath -ldflags "-s -w"`. Новая внешняя Go-зависимость = рост бинарника на роутере: обсуждать.

## Ветки
* `dev` — текущая разработка: работать здесь, в конце каждой задачи обновить `docs/STATUS.md` и отправить изменения в `dev` (`git push origin HEAD:dev`).
* `main` — последняя опубликованная версия. Не отправлять в `main`, не создавать теги и релизы, пока владелец прямо не скажет.

## Релиз (предрелизы `vX.Y.Z-dev`)
```sh
VERSION=v0.1.24-dev ./scripts/release.sh aarch64-k3.10 mipselsf-k3.4    # release/: rtk-*.gz, S99rtk, хук, пример конфига, install.sh
./scripts/build-ipk.sh 0.1.24-dev aarch64-k3.10 mipselsf-k3.4         # .ipk
RTK_REPO=nightyshell/router-toolkit installer-fork/make-installer.sh  # установщики (или скопировать прежние — они не зависят от версии)
cp installer-fork/out-installer/*-installer-rtk.tar.gz release/
VERSION=v0.1.24-dev ./scripts/build.sh x64-k3.2                      # клиент для помощников (amd64)
cp artifacts/x64-k3.2/rtk release/rtk-linux-amd64 && cp artifacts/aarch64-k3.10/rtk release/rtk-linux-arm64
./scripts/sums.sh                                                     # SHA256SUMS на все файлы — последним
gh release create v0.1.24-dev --prerelease --title "…" --notes "…" release/*
```
В релизе 11 стандартных файлов + клиенты для помощников `rtk-linux-amd64`, `rtk-linux-arm64` (не сжаты, их скачивает строка подключения;
собираются `scripts/build.sh x64-k3.2` и `aarch64-k3.10` — это тот же статический бинарник). Стандартные: `50-rtk-netfilter.sh`, `S99rtk`, `SHA256SUMS`, `install.sh`, `rtk-aarch64-k3.10.gz`, `rtk-mipselsf-k3.4.gz`,
`rtk.conf.example`, `rtk_<версия>_aarch64-3.10.ipk`, `rtk_<версия>_mipsel-3.4.ipk`, `aarch64-installer-rtk.tar.gz`, `mipsel-installer-rtk.tar.gz`.
Предрелизами (`--prerelease`) публикуются только тестовые сборки для канала `dev`. Стабильные версии для пользователей канала `main` нужно публиковать как обычные релизы, **без** `--prerelease`.
Историю git не переписывать (никаких force-push/amend опубликованного). Версию поднимать и в README/docs.

`scripts/install.sh` (`curl -fsSL …/install.sh | sh`) берёт новейший релиз выбранного канала (`RTK_CHANNEL=main|dev`; без переменной — сохранённый канал или `main`), сверяет SHA256, сохраняет `rtk.conf`.

## Доступ к роутеру для отладки
1. Помощник присылает владельцу **публичный** ключ (`~/.ssh/id_ed25519.pub`, строка `ssh-ed25519 AAAA… имя`).
2. Владелец: бот → «⚙️ Управление» → «👤 Пользователи и доступ» → «🔑 Ключи для отладки» → «➕ Добавить ключ» (или на роутере `rtk debug key-add` со строкой на stdin).
3. Владелец: «🛠 Доступ для отладки» → срок 1 ч / 3 ч / до закрытия (или `rtk debug open 1`). Бот присылает сообщение с адресами,
   отпечатком ключа хоста, сроком и правилами — его пересылают помощнику.
4. Подключение (пользователь `root`, только ключ):
   * **SSH поверх HTTPS** (нужен только исходящий HTTPS, `HTTPS_PROXY` учитывается) — адреса CloudPub / loca.lt / pinggy / localhost.run /
     cloudflared вида `https://<хост>/ws/<токен>`; готовая строка есть в сообщении бота:
     `curl -fsSLo /tmp/rtk https://github.com/nightyshell/router-toolkit/releases/download/<версия>/rtk-linux-$(uname -m|sed 's/x86_64/amd64/;s/aarch64/arm64/') && chmod +x /tmp/rtk && ssh -o ProxyCommand='/tmp/rtk debug connect https://<хост>/ws/<токен>' -o HostKeyAlias=rtk-<отпечаток> -o StrictHostKeyChecking=accept-new root@rtk`
     (scp: те же `-o`). Альтернатива без rtk: `websocat --binary wss://<хост>/ws/<токен> -H "Bypass-Tunnel-Reminder: 1"` в ProxyCommand.
     Сверяйте отпечаток ключа хоста с сообщением бота;
   * pinggy TCP: `ssh -p <порт> root@<хост>.run.pinggy-free.link` (адрес бесплатно живёт 60 мин, rtk сам перевыпускает — смотрите «🔄 Обновить»);
   * cloudflared (если он установлен на роутере): `ssh -o ProxyCommand="cloudflared access ssh --hostname %h" root@<имя>.trycloudflare.com`
     (у подключающегося нужен `cloudflared`);
   * bore.pub: `ssh -p <порт> root@bore.pub`;
   * если уже есть другой SSH к роутеру — `ssh -L 2222:127.0.0.1:<локальный порт>` (порт есть в сообщении и в `rtk debug status`).
5. Файлы: `scp`/`sftp` или `ssh … 'cat > /tmp/файл' < файл`. Все входы — в живой журнал `/tmp/rtk.log` (открытие/закрытие сессии — одной строкой в `/opt/var/log/rtk-events.log`) и уведомлением владельцу.
6. Закрытие: «⛔ Закрыть» в боте, `rtk debug close`, или само по сроку. Не закрывайте доступ, через который работаете, не предупредив.

Встроенный сервер слушает только `127.0.0.1` и работает только пока сессия открыта; наружу его выводят туннели.
Уведомления о входах сводятся: одно сообщение на ключ за 30 минут (правится: число входов, последний вход, маршруты).
Из России зарубежные туннели (pinggy, bore.pub, cloudflared) могут не подниматься — бот покажет причину у каждого способа.

## Факты о роутере
* KeenOS / клоны (проверено: Cudy WBR3000UAX, aarch64, KeenOS 5.x). Пользовательская среда — BusyBox + Entware в `/opt`.
* Пути: бинарник `/opt/bin/rtk`, конфиг `/opt/etc/rtk/rtk.conf` (0600, **секрет**), ключи отладки `/opt/etc/rtk/debug_authorized_keys`,
  ключ хоста `/opt/etc/rtk/debug_host_ed25519`, журнал `/tmp/rtk.log`, состояние `/tmp/rtk-run/rtk-*.json` (tmpfs; перезапуск демона сохраняет сессию, но меняет секрет WS-входа — так задумано),
  init `/opt/etc/init.d/S99rtk` (`restart`), хук `/opt/etc/ndm/netfilter.d/50-rtk.sh`.
* SSH Entware — обычно dropbear на порту 222 (порт 22 занят прошивкой). Не останавливайте его.
* Нет команды `timeout`; `sleep` BusyBox — только целые секунды; `nc` урезанный; `ip` BusyBox (без `-s`, `-j`).
* `/opt` маленький (свободно может быть ~10 МБ): проверяйте `df -k /opt` перед копированием, не оставляйте мусор, временное — в `/tmp` (ОЗУ).
* KeenDNS на клонах обычно отсутствует; белого IP часто нет.
* Время в сообщениях — время роутера (часовой пояс из прошивки).

## Жёсткие правила (обязательно)
- **Каждая горутина — через `safe.Go`/`defer safe.Recover("имя")`, каждый `time.AfterFunc` — с `defer safe.Recover`.** Паника без recover роняет весь демон, а init-скрипт Entware его не поднимает. Любое сетевое ожидание — со сроком (ctx/deadline); цикл опроса Telegram не должен завершаться и не должен ждать без срока (см. docs/BOT.md, v0.1.19).
1. **Никогда** не вызывать `/rci/parse` (выполняет команды) и не писать конфигурацию через RCI. Чтение — `GET /rci/show/...`.
2. Никаких операций с накопителями (fsck, tune2fs, разметка, форматирование, mount/umount) без явного согласия владельца в этом разговоре.
3. Не перезагружать роутер и не перезапускать прошивочные службы без согласия.
4. Не выводить и не пересылать `rtk.conf`, токены бота/CloudPub, пароли, закрытые ключи. В логах — маскировать.
5. Не убивать туннель/SSH, через который вы подключены (и туннели владельца) — сначала договориться о другом пути.
6. Перед удалением файлов пользователя — спросить. Свои временные файлы — убирать за собой.
7. Не регистрировать аккаунты от имени владельца.
8. В репозиторий и документацию — без секретов и персональных данных (ID Telegram, IP, MAC, имена сетей).

## Ограничения в России
* Зарубежные туннели (pinggy, localhost.run, serveo, bore.pub, cloudflared, srv.us, loca.lt) часто режутся на стороне клиента/провайдера;
  CloudPub (серверы в России) — рабочий вариант для веб-интерфейсов (бесплатный тариф — HTTP).
* Telegram может быть доступен не по всем маршрутам — rtk выбирает рабочий (`rtk net tg`).
* KeenDNS на клонах нет.

Дальше: [CONTRIBUTING.md](CONTRIBUTING.md) (как участвовать и что в планах), `docs/ARCHITECTURE.md`, `docs/BOT.md`.

## Правила ресурсосбережения (NAND-флеш и RAM)

1. **Минимизация записей на NAND (`/opt`)**:
   - Все частые/эфимерные файлы (`heartbeat`, `pid`, `ready`, `rtk-updating`, `bot-state`) хранятся в tmpfs (`/tmp/rtk-run`), **никогда** на `/opt/var/run`.
   - Основной рабочий лог (`rlog`) пишется в tmpfs (`/tmp/rtk.log`) или на USB (`<usb>/rtk-logs/rtk.log`, если примонтирован USB-раздел) с кольцевой ротацией по размеру.
   - На `/opt` пишутся только: изменения конфига пользователем, обновления бинарника/пакетов и редкие важные события в `/opt/var/log/rtk-events.log` (потолок 64 КиБ, через `rlog.PersistEvent`: старт/останов, срабатывание сторожа, обновление, разметка, бэкап/восстановление, установка/удаление приложений, смена расписания перезагрузки).
   - USB-разделы монтировать с `noatime` (указано в подсказках мастера разметки).
2. **Адаптивный бюджет RAM (`internal/memlimit`)**:
   - В `S99rtk` не зашивать жёсткий `GOMEMLIMIT` — при старте `cmd/rtk/main.go` сам читает `/proc/meminfo` (`MemTotal`) и выбирает профиль (переопределяется явным `GOMEMLIMIT` в окружении):
     - `≤ 160 МБ` (роутеры 128 МБ): `GOMEMLIMIT=14MiB`, `GOGC=30`, лог `64 КиБ`.
     - `161–320 МБ` (роутеры 256 МБ): `GOMEMLIMIT=24MiB`, `GOGC=50`, лог `128 КиБ`.
     - `> 320 МБ` (роутеры 512+ МБ): `GOMEMLIMIT=40MiB`, `GOGC=75`, лог `256 КиБ`.
   - Крупные операции (архивация/распаковка бэкапа, резка > 50 МБ, отправка `sendDocument` через `io.Pipe` + `multipart.Writer`) выполняются строго потоково, без загрузки файлов целиком в RAM.
   - Сборка бинарника: `-ldflags "-s -w" -trimpath`, без UPX (распакованный UPX-бинарник сидит в анонимной RAM целиком вместо file-backed mmap).
3. **`/opt/var/run` — НЕ tmpfs.** На части моделей (например, MT7621 с UBIFS) `/opt/var/run` лежит на внутренней флешке;
   tmpfs там только `/tmp`. Все runtime-файлы rtk — только в `runDir` (`/tmp/rtk-run`, переопределяется `RTK_RUN_DIR`).
   Демон при старте один раз убирает свои файлы ≤ 0.1.21 (`/opt/var/run/rtk-alive|rtk-daemon.pid|rtk-watchdog.pid|rtk-updating|rtk-debug.json|rtk-access.json|rtk-bot.ready|rtk-bot-state.json`),
   переносит до 40 важных строк старого `/opt/var/log/rtk.log` в `rtk-events.log` и удаляет старый журнал. Чужие файлы не трогаются.
4. **Шум журнала:** повторы одинаковых ошибок туннелей сворачиваются (`rlog.Repeat`: первая строка + «повторилось N раз»),
   HTML-тела ошибок режутся до одной короткой строки (`rlog.ShortErr`), нажатия кнопок и входы по SSH — только в живой журнал.
5. **USB-журнал** выбирается, только если каталог — настоящая точка монтирования (`rlog.IsMountPoint`: st_dev ≠ родителя или есть в `/proc/mounts`).
6. **Сторож** (`rtk watchdog`) работает с `GOMEMLIMIT=8MiB`, `GOGC=20`, а на MIPS с RAM ≤ 256 МБ — `GOMAXPROCS=2`.
7. **BusyBox на Keenetic** не умеет `stat -c`, `ls -e`, `getconf`. В `install.sh`, `S99rtk`, хуках — только `df -kP … | awk 'END{print $(NF-2)}'`,
   `wc -c <`, `[ -L ]`, `readlink`, `awk` по `/proc/mounts`.

