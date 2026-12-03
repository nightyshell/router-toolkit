# Архитектура rtk

## 1. Решения
* **Язык — Go, только стандартная библиотека, `CGO_ENABLED=0`.** Один статический бинарник,
  не зависит от glibc/библиотек Entware, кросс-сборка одной командой под aarch64, mipsel/mips (softfloat), armv7, x86_64.
  Go ≥1.24 требует ядро Linux ≥3.2 (go.dev/wiki/MinimumRequirements) — подходит для 3.10 (aarch64) и 3.4 (mipsel);
  MIPS-сборка — MIPS32r1, `GOMIPS=softfloat` (нет FPU на MT7621/MT7628).
  Прецеденты Go-демонов на Keenetic: MagiTrickle, awg-manager, keenetic-white-ip.
* **Размер (измерено, `-s -w -trimpath`):** aarch64 6,9 МБ (gzip 2,8 МБ), mipsel 8,3 МБ (gzip 3,0 МБ).
  Исключение модулей build-тегами почти не уменьшает размер: основную часть занимают `net/http` + `crypto/tls`,
  нужные всем модулям. UPX не используется: распакованный образ лежит в RAM целиком.
* **RAM:** `debug.SetMemoryLimit(24 MiB)`, `GOGC=50`, без HTTP/2, по 1–2 idle-соединения.
  Измерено на x86_64 (прокси-оценка): демон в простое ~8,6 МБ RSS, пик при TLS-проверках ~12–14 МБ.
  На роутере не измерялось. Для 256 МБ (mipsel) запас большой.
* **Внешние программы — только по требованию**: `dbclient` (уже есть в базовой установке Entware),
  `e2fsprogs/tune2fs/parted` (ставятся мастером накопителей), `cloudflared` (~25–29 МБ, только на USB),
  `wgcf` (скачивается во временный каталог и удаляется).
* **Конфиг:** плоский `key = value` (`/opt/etc/rtk/rtk.conf`), без YAML/JSON-парсеров.
* **Состояние:** `/opt/etc/rtk/*.json` (мало записей). Логи — stdout демона/syslog, не на NAND.

## 2. Слои и модули
```
cmd/rtk/            main, единая точка запуска команд (core.Exec), mod_*.go — «клей» модулей (build-теги no_<модуль>)
internal/core       реестр модулей, Command{Name,Help,TG,Admin,Menu}, UI (Choose/Confirm) для CLI и Telegram
internal/config     key=value
internal/keenetic   RCI-клиент + таблица функций веб-интерфейса (Features) + ndmc
internal/tgbot      Bot API: long polling, inline-меню, вопросы, подтверждения, белый список
internal/netx       маршруты: direct | iface:<имя> (SO_BINDTODEVICE) | socks5:// | http:// CONNECT
internal/tgcheck    проверка api.telegram.org и подсетей cidr.txt, выбор маршрута по цепочке
internal/ipcheck    белый/серый IP
internal/remote     правила iptables с TTL + DuckDNS
internal/tunnel     localhost.run / pinggy (через dbclient), cloudflared Quick Tunnel
internal/apps       каталог веб-приложений Entware и их портов
internal/storage    диагностика, советчик, исполнитель планов
internal/pkg        opkg и профили
internal/warp       wgcf -> профиль WARP
```
Каждая команда модуля автоматически доступна в CLI (`rtk <модуль> <команда>`) и в боте
(`/<модуль>_<команда>` и кнопкой в разделе `Menu`). Новый модуль = файл `cmd/rtk/mod_x.go` + пакет `internal/x`.

## 3. Telegram-бот (главный интерфейс)
* Long polling `getUpdates` — входящие соединения не нужны, работает за серым IP.
* Меню: разделы из `Command.Menu` (📊 Система, 🌐 Интернет, 👥 Клиенты, 📶 Wi-Fi, 🔀 Правила, 💾 Накопители,
  ⬆️ Обновления, 📜 Журнал, 📦 Пакеты, 🔓 Удалённый доступ, 🧭 Диагностика, 🛡 Обход/WARP).
* Права: `bot.allowed_users` (Telegram user ID; владелец 187094744). Сообщения и нажатия кнопок от других ID игнорируются (покрыто тестом).
* Опасные действия (`Admin`): обязательный второй шаг — кнопка «Да, выполнить для <объект>»; в CLI — ввод имени объекта.
  Разрушительные действия мастера накопителей подтверждаются именем диска (`/dev/sda`).
* Одна выполняемая команда на чат; таймаут вопроса 10 мин; ответ обрезается до лимита Telegram.
Подробно и таблица функций веб-интерфейса — `docs/BOT.md`.

## 4. Белый / серый IP
1. Адрес WAN: из конфига или адрес исходящего маршрута (TODO: точнее — RCI `show/wans`, как в keenetic-white-ip).
2. Внешний адрес: api.ipify.org → ipv4.icanhazip.com → checkip.amazonaws.com.
3. Частный (RFC1918) или CGNAT (100.64/10) на WAN, либо WAN ≠ внешний → **серый**; иначе **белый**
   (входящие возможны, если провайдер не фильтрует порты — активной проверки извне пока нет).
4. Отдельно показываются глобальные IPv6 — это путь удалённого доступа даже при сером IPv4.

## 5. Удалённый доступ
| | Белый IP | Серый IP |
|---|---|---|
| Как | цепочка `RTK_IN` в `INPUT` на WAN, правило на порт, TTL (по умолчанию 2 ч), опционально источник CIDR | обратный туннель к бесплатному сервису |
| Имя | DuckDNS (бесплатно, HTTP API) или IP | домен туннеля |
| Живучесть | NDMS перезаписывает netfilter → хук `/opt/etc/ndm/netfilter.d/50-rtk.sh` вызывает `rtk remote fw-apply` | туннели живут в процессе демона, закрываются по TTL |
| SSH | порт dropbear (222/22) | пока нет (нужен TCP-туннель; план — Go-SSH-клиент с TCP-режимом pinggy/localhost.run или ttyd) |

Бесплатные туннели (ограничения из их документации):
* **Cloudflare Quick Tunnel** — без аккаунта, домен `*.trycloudflare.com` меняется при каждом запуске, до 200 одновременных запросов, без SSE, «для тестов». Требует `cloudflared` ~25,7 МБ (aarch64) / ~29 МБ (mipsel) — только на USB.
* **localhost.run** — без клиента и аккаунта (SSH), домен регулярно меняется, общий канал.
* **pinggy** — SSH на порт 443, бесплатный туннель 60 минут.
* **ngrok** — 1 постоянный dev-домен, 1 ГБ/мес, межстраничное предупреждение в браузере; нужен аккаунт и агент — не интегрирован.
* Свой домен + Cloudflare named tunnel — стабильно, но нужен домен и аккаунт (вне «бесплатно без регистрации»).
Порты веб-приложений (из их документации): awg-manager 2222 (читается из settings.json), MagiTrickle 8080,
firc 666 (запасные 999/1666/2666/9999), z2k-панель 8088 (без пароля по умолчанию!), nfqws-keenetic-web 90, nfqws2-ui 8090, Clash API UI 9090.

## 6. Доступ к Telegram: цепочка запасных вариантов
Проба = TCP+TLS к `api.telegram.org:443` и HTTP-ответ Bot API. Первый успешный маршрут используется; при ошибке getUpdates — переизбрание с backoff до 10 мин.
1. `tg.routes` из конфига (явные предпочтения).
2. `direct` — маршрут по умолчанию.
3. Каждый поднятый интерфейс с адресом (`iface:<имя>`, SO_BINDTODEVICE): второй WAN, LTE, VPN-интерфейсы NDMS (nwg*, ppp*, tun*).
4. Локальные прокси установленных утилит (`tg.proxies`: socks5/http inbound sing-box, xray, mihomo; firc/MagiTrickle маршрутизируют домены через интерфейсы — тогда шаг 3 уже их покрывает).
   nfqws2/z2k — DPI-обход «прозрачно» для всего роутера; если они включены и покрывают Telegram, сработает уже `direct`.
5. WARP: `rtk warp register` → профиль WireGuard → импорт в штатный WireGuard KeeneticOS → `tg.warp_iface`.
   Автоимпорт в NDMS не реализован (нужно снять точный синтаксис с устройства).
Отдельно `rtk net tgcidr` проверяет TCP-доступ к адресу из каждой IPv4-подсети `core.telegram.org/resources/cidr.txt` (встроенная копия от 2026-12-03 + обновление).

## 7. Установка
* `scripts/install.sh`: определяет архитектуру по `opkg print-architecture` (`*_kn`), ставит curl+ca-bundle при необходимости,
  качает `rtk-<arch>.gz` из GitHub Releases, сверяет SHA256, проверяет запуск, ставит init `S99rtk`, ndm-хук и конфиг (600).
* `.ipk` (`scripts/build-ipk.sh`) — для своего opkg-репозитория (как делают awg-manager/firc/MagiTrickle).
* «Встроить в установщик Entware»: официальный архив = файлы /opt + `etc/init.d/doinstall` → `bin/install`;
  `installer-fork/make-installer.sh` вставляет шаг `[6/6] rtk` перед самоудалением установщика и перепаковывает.
  Работает с командой прошивки `opkg disk storage:/ <url>`. Минус: при каждом обновлении официального установщика надо перепаковывать; на устройстве не проверено.

## 8. Статус проверки (на 2026-12-03)
Проверено на машине разработки (x86_64, Debian; aarch64/mipsel — под qemu-user):
* сборка всех архитектур, размеры; `rtk version`, `net ip`, `net tg`, `router probe` запускаются под qemu-aarch64/qemu-mipsel;
* проба Telegram и подсетей cidr.txt (9/9 доступны с машины разработки), определение серого IP;
* парсер суперблока ext4 на образе `mkfs.ext4` с опциями Flashkeen; `tune2fs -E mount_opts` принимает только одну опцию;
* бот: белый список и двухшаговое подтверждение — тест с фейковым Bot API;
* советчик накопителей не предлагает разрушительных действий для здоровой ФС — тест;
* официальный установщик Entware распакован и изучен; форк-установщик собирается и проходит `sh -n`.
Не проверено (нет доступа к роутеру): всё, что касается RCI/ndmc, iptables/ndm-хуков, dbclient-туннелей,
реальной флешки, RSS на роутере, установки. URL-формат localhost.run/pinggy в выводе dbclient не проверен.
