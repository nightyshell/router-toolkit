#!/bin/sh
# Установка и обновление rtk одной командой (консоль Entware):
#   curl -fsSL https://raw.githubusercontent.com/nightyshell/router-toolkit/main/scripts/install.sh | sh
# Повторный запуск = обновление до новейшего релиза (конфиг сохраняется, демон перезапускается).
#
# Переменные окружения (все необязательные):
#   RTK_VERSION=v0.1.9-dev  поставить конкретную версию (тег релиза) вместо новейшей
#   RTK_REPO=owner/repo     другой репозиторий (по умолчанию nightyshell/router-toolkit)
#   RTK_DRY_RUN=1           только скачать и проверить контрольные суммы, ничего не устанавливать
#   RTK_ARCH=aarch64-3.10   архитектура Entware вручную (для проверки не на роутере)
#   RTK_FORCE=1             переустановить, даже если эта версия уже стоит
#   RTK_INSECURE=1          крайний случай: не проверять сертификат сервера (контрольная сумма берётся оттуда же — защита слабая)
set -eu
REPO=${RTK_REPO:-nightyshell/router-toolkit}
VER=${RTK_VERSION:-}
DRY=${RTK_DRY_RUN:-0}
BIN=/opt/bin/rtk
ETC=/opt/etc/rtk

say() { echo "[rtk] $*"; }
die() { echo "[rtk] ОШИБКА: $*" >&2; exit 1; }

if [ "$DRY" != 1 ] || [ -z "${RTK_ARCH:-}" ]; then
  [ -d /opt/etc ] || die "Entware не найден (/opt/etc). Сначала установите Entware на роутер."
  command -v opkg >/dev/null || die "нет opkg"
fi

# --- архитектура Entware: строка вида "arch aarch64-3.10_kn 300" ---
if [ -n "${RTK_ARCH:-}" ]; then EARCH=$RTK_ARCH
else
  EARCH=$(opkg print-architecture | awk '$2 ~ /_kn$/ {print $2}' | tail -1)
  [ -n "$EARCH" ] || EARCH=$(opkg print-architecture | awk '$2!="all" && $2!="noarch" {print $2}' | tail -1)
fi
case "$EARCH" in
  aarch64-3.10*)  ASSET=aarch64-k3.10 ;;
  mipsel-3.4*)    ASSET=mipselsf-k3.4 ;;
  mips-3.4*)      ASSET=mipssf-k3.4 ;;
  armv7*)         ASSET=armv7sf-k3.2 ;;
  x64*|x86_64*)   ASSET=x64-k3.2 ;;
  *) die "архитектура '$EARCH' не поддерживается (готовы сборки для aarch64 и mipsel)";;
esac
say "архитектура Entware: $EARCH -> $ASSET"

# --- curl с актуальными сертификатами: busybox wget прошивки часто не умеет HTTPS, а CA-пакет бывает старым ---
if ! command -v curl >/dev/null; then
  [ "$DRY" = 1 ] && die "нет curl (opkg install curl ca-bundle)"
  say "ставлю curl и ca-bundle"
  opkg update >/dev/null 2>&1 </dev/null || true
  opkg install curl ca-bundle >/dev/null </dev/null || die "не удалось поставить curl: opkg install curl ca-bundle"
fi
CURL="curl -fsSL --retry 3 --connect-timeout 15"
for f in /opt/etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt; do
  [ -r "$f" ] && { CURL="$CURL --cacert $f"; break; }
done
if [ "${RTK_INSECURE:-0}" = 1 ]; then CURL="$CURL -k"; say "ВНИМАНИЕ: проверка сертификатов отключена (RTK_INSECURE=1)"; fi
fetch() { $CURL -o "$2" "$1"; }

# Проверка связи и сертификатов; при ошибке сертификата — обновляем ca-bundle и пробуем ещё раз.
if ! $CURL -o /dev/null "https://api.github.com/" 2>/dev/null; then
  if [ "$DRY" != 1 ] && command -v opkg >/dev/null; then
    say "HTTPS к GitHub не открылся — обновляю ca-bundle и пробую снова"
    opkg update >/dev/null 2>&1 </dev/null || true
    opkg install ca-bundle >/dev/null 2>&1 </dev/null || opkg upgrade ca-bundle curl >/dev/null 2>&1 </dev/null || true
    for f in /opt/etc/ssl/certs/ca-certificates.crt; do [ -r "$f" ] && CURL="curl -fsSL --retry 3 --connect-timeout 15 --cacert $f"; done
  fi
  $CURL -o /dev/null "https://api.github.com/" 2>/dev/null || die "нет HTTPS-соединения с GitHub (проверьте интернет и время на роутере; крайний случай — RTK_INSECURE=1)"
fi

# --- какая версия: заданная или новейшая, включая предрелизы (releases/latest их не видит) ---
if [ -z "$VER" ]; then
  VER=$($CURL "https://api.github.com/repos/$REPO/releases?per_page=1" 2>/dev/null | grep -m1 '"tag_name"' | sed 's/.*"tag_name"[^"]*"\([^"]*\)".*/\1/' || true)
  if [ -z "$VER" ]; then # лимит API (60 запросов в час с одного адреса) — берём страницу релизов
    VER=$($CURL "https://github.com/$REPO/releases" 2>/dev/null | grep -o "/$REPO/releases/tag/[^\"]*" | head -1 | sed 's#.*/tag/##' || true)
  fi
  [ -n "$VER" ] || die "не удалось узнать новейшую версию. Укажите её сами: RTK_VERSION=v0.1.9-dev"
fi
BASE="https://github.com/$REPO/releases/download/$VER"
WANT=${VER#v}
say "версия релиза: $VER"

if [ "$DRY" != 1 ] && [ "${RTK_FORCE:-0}" != 1 ] && [ -x "$BIN" ]; then
  HAVE=$("$BIN" version 2>/dev/null | awk '{print $2}' || true)
  if [ "$HAVE" = "$WANT" ]; then say "уже установлена версия $HAVE (RTK_FORCE=1 — переустановить)"; exit 0; fi
  [ -n "$HAVE" ] && say "сейчас стоит $HAVE, обновляю до $WANT"
fi

TMPROOT=/opt/tmp; [ -d "$TMPROOT" ] || TMPROOT=/tmp
TMP=$TMPROOT/rtk-install.$$
mkdir -p "$TMP"; trap 'rm -rf "$TMP"' EXIT
fetch "$BASE/SHA256SUMS" "$TMP/SHA256SUMS" || die "в релизе $VER нет SHA256SUMS (проверьте версию: https://github.com/$REPO/releases)"
grep -q " rtk-$ASSET.gz\$" "$TMP/SHA256SUMS" || die "в релизе $VER нет сборки для $ASSET"

# fetch_ok <файл> [куда положить]: скачать и сверить с SHA256SUMS
fetch_ok() {
  fetch "$BASE/$1" "$TMP/$1" || die "не удалось скачать $1"
  want=$(grep " $1\$" "$TMP/SHA256SUMS" | awk '{print $1}')
  if [ -n "$want" ]; then
    got=$(sha256sum "$TMP/$1" | awk '{print $1}')
    [ "$want" = "$got" ] || die "контрольная сумма $1 не совпала (ожидалась $want, получена $got)"
  else
    say "ВНИМАНИЕ: для $1 нет контрольной суммы в SHA256SUMS"
  fi
}
fetch_ok "rtk-$ASSET.gz"
fetch_ok S99rtk
fetch_ok 50-rtk-netfilter.sh
fetch_ok rtk.conf.example
gunzip -c "$TMP/rtk-$ASSET.gz" > "$TMP/rtk" && chmod 755 "$TMP/rtk"
if [ "$DRY" = 1 ]; then
  say "проверка: контрольные суммы сошлись (rtk-$ASSET.gz, S99rtk, 50-rtk-netfilter.sh, rtk.conf.example); размер бинарника $(wc -c < "$TMP/rtk") байт"
  say "DRY RUN: ничего не установлено"
  exit 0
fi
"$TMP/rtk" version >/dev/null || die "бинарник не запускается на этом устройстве (архитектура $EARCH?)"
NEWV=$("$TMP/rtk" version | awk '{print $2}')

WAS_RUNNING=0
if [ -x /opt/etc/init.d/S99rtk ]; then
  pidof rtk >/dev/null 2>&1 && WAS_RUNNING=1
  /opt/etc/init.d/S99rtk stop >/dev/null 2>&1 </dev/null || true
fi
BIN_SZ=$(wc -c < "$TMP/rtk")
NEED_KB=$(( (BIN_SZ / 1024) + 4096 ))
# BusyBox на Keenetic: нет stat -c, ls -e, getconf; df может перенести длинное имя устройства (ubi0:…)
# на отдельную строку — поэтому -P и берём 4-е поле с конца последней строки.
free_kb() { df -kP "$1" 2>/dev/null | awk 'END{print $(NF-2)}'; }
# Точка монтирования USB: путь (или его родитель для RTK/apps) должен быть в /proc/mounts.
is_mnt() { awk -v p="$1" '$2==p{f=1} END{exit !f}' /proc/mounts 2>/dev/null; }
AVAIL_KB=$(free_kb "$(dirname "$BIN")")
if [ -n "$AVAIL_KB" ] && [ "$AVAIL_KB" -lt "$NEED_KB" ]; then
  USB_DST=""
  for d in /tmp/mnt/APPS /tmp/mnt/RTK/apps /tmp/mnt/RTKUTIL; do
    m=$d; [ "$d" = /tmp/mnt/RTK/apps ] && m=/tmp/mnt/RTK
    if [ -d "$d" ] && is_mnt "$m"; then
      UKB=$(free_kb "$d")
      if [ -n "$UKB" ] && [ "$UKB" -ge "$NEED_KB" ]; then
        USB_DST="$d/rtk"
        break
      fi
    fi
  done
  [ -n "$USB_DST" ] || die "мало места в $(dirname "$BIN") (${AVAIL_KB} КБ < ${NEED_KB} КБ) и USB-раздел APPS не найден"
  mkdir -p "$USB_DST"
  say "на внутренней памяти мало места — ставлю бинарник на USB: $USB_DST/rtk (симлинк $BIN)"
  cp "$TMP/rtk" "$USB_DST/rtk.new" && mv "$USB_DST/rtk.new" "$USB_DST/rtk" && chmod 755 "$USB_DST/rtk"
  rm -f "$BIN" && ln -s "$USB_DST/rtk" "$BIN"
else
  cp "$TMP/rtk" "$BIN.new" && mv "$BIN.new" "$BIN"
fi
mkdir -p "$ETC" /opt/etc/ndm/netfilter.d /opt/etc/init.d
cp "$TMP/S99rtk" /opt/etc/init.d/S99rtk && chmod 755 /opt/etc/init.d/S99rtk
cp "$TMP/50-rtk-netfilter.sh" /opt/etc/ndm/netfilter.d/50-rtk.sh && chmod 755 /opt/etc/ndm/netfilter.d/50-rtk.sh
[ -f "$ETC/rtk.conf" ] || cp "$TMP/rtk.conf.example" "$ETC/rtk.conf"
chmod 600 "$ETC/rtk.conf"

say "установлено: rtk $NEWV"
if grep -q '^bot.token' "$ETC/rtk.conf" 2>/dev/null; then
  if [ "$WAS_RUNNING" = 1 ]; then /opt/etc/init.d/S99rtk start >/dev/null 2>&1 </dev/null && say "демон перезапущен"; fi
else
  say "дальше: rtk setup  (создайте бота у @BotFather, введите токен, привяжите владельца; демон запустится сам)"
fi
