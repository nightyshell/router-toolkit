# rtk — router toolkit для Entware (Keenetic и клоны)

Одна утилита (один статический бинарник на Go, без зависимостей от библиотек Entware) из модулей:

| Модуль | Что делает |
|---|---|
| `bot` | **Главный интерфейс** — Telegram-бот: меню с кнопками, вопросы-варианты, подтверждения опасных действий, белый список user ID |
| `router` | Слой доступа к функциям веб-интерфейса Keenetic: чтение через RCI (`localhost:79/rci`), изменения через `ndmc` |
| `storage` | Накопители: диагностика флешки, советы, мастер `doctor` (fsck, tune2fs, переразметка/форматирование) |
| `pkg` | opkg: профили пакетов, установка/удаление, обновления |
| `net` | Белый/серый IP, доступ к Telegram по всем маршрутам, проверка подсетей Telegram |
| `remote` | Удалённый доступ к веб-интерфейсам и SSH: порт на WAN (белый IP) или туннель (серый IP) |
| `warp` | Бесплатный профиль Cloudflare WARP как последний запасной путь |
| `sys` | Сведения о системе и самом rtk |

Статус: **каркас 0.1.2-dev**. Собирается и проходит тесты; часть функций (`router probe`, журнал, компоненты, `storage diag`) проверена на Cudy WBR3000UAX с KeenOS 5.1.10.
Что проверено, а что нет — `docs/ARCHITECTURE.md` (раздел «Статус проверки»).

## Установка (план, после публикации релиза)
```sh
curl -fsSL https://raw.githubusercontent.com/OWNER/router-toolkit/main/scripts/install.sh | sh
```
Либо Entware + rtk одной командой прошивки (см. `installer-fork/`):
```
opkg disk storage:/ https://<хостинг>/aarch64-installer-rtk.tar.gz
```

## Сборка
```sh
./scripts/build.sh                 # все архитектуры -> artifacts/<entware-arch>/rtk
./scripts/release.sh               # + release/ с .gz и SHA256SUMS
./scripts/build-ipk.sh 0.1.2-dev       # .ipk для opkg
go test ./...
```
Документация: `docs/ARCHITECTURE.md`, `docs/DEVELOPMENT.md`, `docs/STORAGE.md`, `docs/BOT.md`, `docs/SECURITY.md`, `docs/SOURCES.md`.
