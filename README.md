# rtk — router toolkit для Entware (Keenetic и клоны)

Одна утилита (один статический бинарник на Go, без зависимостей от библиотек Entware) из модулей:

| Модуль | Что делает |
|---|---|
| `bot` | **Главный интерфейс** — Telegram-бот: меню с кнопками, вопросы-варианты, подтверждения опасных действий, белый список user ID |
| `router` | Слой доступа к функциям веб-интерфейса Keenetic: чтение через RCI (`localhost:79/rci`), изменения через `ndmc` |
| `storage` | Накопители: диагностика флешки, советы, мастер `doctor` (fsck, tune2fs, переразметка/форматирование) |
| `pkg` | opkg: профили пакетов, установка/удаление, обновления |
| `net` | Белый/серый IP, доступ к Telegram по всем маршрутам, проверка подсетей Telegram |
| `remote` | Удалённый доступ к веб-интерфейсам и SSH: порт на WAN (белый IP) или туннели: 🇷🇺 CloudPub (серверы в России — открывается из РФ без VPN; бесплатный аккаунт, токен подключается в боте) и зарубежные без регистрации (srv.us, loca.lt, bore.pub, pinggy, localhost.run, serveo, cloudflared) — все сразу, одна ссылка с ключом на каждый |
| `warp` | Бесплатный профиль Cloudflare WARP как последний запасной путь |
| `sys` | Сведения о системе и самом rtk |

Статус: **0.1.12-dev** (предрелиз). Собирается и проходит тесты; проверено на Cudy WBR3000UAX с KeenOS 5.1.10 (aarch64) — в том числе Telegram-бот, удалённый доступ через туннели, диагностика накопителя.
Что проверено, а что нет — `docs/ARCHITECTURE.md` (раздел «Статус проверки»).

## Установка
Нужен Entware на роутере (консоль: SSH на порт Entware или терминал на USB-накопителе). Одна команда:
```sh
curl -fsSL https://raw.githubusercontent.com/nightyshell/router-toolkit/main/scripts/install.sh | sh
```
Скрипт сам определяет архитектуру (aarch64 / mipsel), берёт **новейший релиз, включая предрелизы**, проверяет SHA256 по `SHA256SUMS`,
ставит бинарник, init-скрипт и хук netfilter, сохраняет существующий `rtk.conf` и перезапускает демон. Повторный запуск = обновление.
Если на роутере нет `curl` или он не принимает сертификаты, скрипт ставит/обновляет `curl` и `ca-bundle` через opkg.
Дальше: `rtk setup` — создать бота у @BotFather и привязать владельца.

Переменные: `RTK_VERSION=v0.1.12-dev` (конкретная версия), `RTK_DRY_RUN=1` (только скачать и проверить суммы),
`RTK_FORCE=1` (переустановить ту же версию), `RTK_REPO=владелец/репозиторий`, `RTK_ARCH=aarch64-3.10` (архитектура вручную).
Пример: `curl -fsSL …/install.sh | RTK_VERSION=v0.1.12-dev sh`.

Вручную: скачайте `rtk_<версия>_<архитектура>.ipk` со [страницы релизов](https://github.com/nightyshell/router-toolkit/releases) и `opkg install` его.

### Entware + rtk одной командой прошивки
Готовые установщики Entware, в которые добавлен шаг установки rtk (собираются `installer-fork/make-installer.sh`
из официальных установщиков Entware; прошивка Keenetic ставит Entware на накопитель и в конце запускает `install.sh`):
```sh
# aarch64 (проверено на Cudy WBR3000UAX)
opkg disk storage:/ https://github.com/nightyshell/router-toolkit/releases/download/v0.1.12-dev/aarch64-installer-rtk.tar.gz
# mipsel (роутеры на MIPS; на железе не проверялось)
opkg disk storage:/ https://github.com/nightyshell/router-toolkit/releases/download/v0.1.12-dev/mipsel-installer-rtk.tar.gz
```
`storage:/` — имя вашего накопителя в прошивке. Если на этапе установки у роутера нет интернета, Entware всё равно установится,
а rtk можно добавить командой из раздела «Установка».

## Сборка
```sh
./scripts/build.sh                 # все архитектуры -> artifacts/<entware-arch>/rtk
./scripts/release.sh               # + release/ с .gz и SHA256SUMS
./scripts/build-ipk.sh 0.1.9-dev       # .ipk для opkg
go test ./...
```
Документация: `docs/ARCHITECTURE.md`, `docs/DEVELOPMENT.md`, `docs/STORAGE.md`, `docs/BOT.md`, `docs/SECURITY.md`, `docs/SOURCES.md`.
