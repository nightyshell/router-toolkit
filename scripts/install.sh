#!/bin/sh
# Установка rtk одной командой (консоль Entware):
#   curl -fsSL https://raw.githubusercontent.com/OWNER/router-toolkit/main/scripts/install.sh | sh
# Повторный запуск = обновление (конфиг сохраняется).
set -eu
REPO=${RTK_REPO:-OWNER/router-toolkit}
VER=${RTK_VERSION:-latest}
BIN=/opt/bin/rtk
ETC=/opt/etc/rtk

say() { echo "[rtk] $*"; }
die() { echo "[rtk] ОШИБКА: $*" >&2; exit 1; }

[ -d /opt/etc ] || die "Entware не найден (/opt/etc)"
command -v opkg >/dev/null || die "нет opkg"

# Архитектура Entware: строка вида "arch aarch64-3.10_kn 300" (как в документации awg-manager/firc)
EARCH=$(opkg print-architecture | awk '$2 ~ /_kn$/ {print $2}' | tail -1)
[ -n "$EARCH" ] || EARCH=$(opkg print-architecture | awk '$2!="all" && $2!="noarch" {print $2}' | tail -1)
case "$EARCH" in
  aarch64-3.10*)  ASSET=aarch64-k3.10 ;;
  mipsel-3.4*)    ASSET=mipselsf-k3.4 ;;
  mips-3.4*)      ASSET=mipssf-k3.4 ;;
  armv7*)         ASSET=armv7sf-k3.2 ;;
  x64*|x86_64*)   ASSET=x64-k3.2 ;;
  *) die "архитектура '$EARCH' не поддерживается (см. docs/DEVELOPMENT.md)";;
esac
say "архитектура Entware: $EARCH -> $ASSET"

if ! command -v curl >/dev/null; then
  say "ставлю curl и ca-bundle (busybox wget прошивки может не поддерживать HTTPS)"
  opkg update >/dev/null && opkg install curl ca-bundle >/dev/null || die "не удалось поставить curl"
fi
fetch() { curl -fsSL --retry 3 --connect-timeout 10 -o "$2" "$1"; }

if [ "$VER" = latest ]; then BASE="https://github.com/$REPO/releases/latest/download"
else BASE="https://github.com/$REPO/releases/download/$VER"; fi

TMP=/opt/tmp/rtk.$$
mkdir -p "$TMP"; trap 'rm -rf "$TMP"' EXIT
fetch "$BASE/rtk-$ASSET.gz" "$TMP/rtk-$ASSET.gz" || die "загрузка не удалась"
fetch "$BASE/SHA256SUMS" "$TMP/SHA256SUMS" || die "нет SHA256SUMS"
( cd "$TMP" && grep " rtk-$ASSET.gz\$" SHA256SUMS | sha256sum -c - >/dev/null ) || die "контрольная сумма не совпала"
gunzip -c "$TMP/rtk-$ASSET.gz" > "$TMP/rtk" && chmod 755 "$TMP/rtk"
"$TMP/rtk" version >/dev/null || die "бинарник не запускается на этом устройстве"

[ -x /opt/etc/init.d/S99rtk ] && /opt/etc/init.d/S99rtk stop >/dev/null 2>&1 || true
mv "$TMP/rtk" "$BIN"
mkdir -p "$ETC" /opt/etc/ndm/netfilter.d
fetch "$BASE/S99rtk" /opt/etc/init.d/S99rtk && chmod 755 /opt/etc/init.d/S99rtk
fetch "$BASE/50-rtk-netfilter.sh" /opt/etc/ndm/netfilter.d/50-rtk.sh && chmod 755 /opt/etc/ndm/netfilter.d/50-rtk.sh
[ -f "$ETC/rtk.conf" ] || fetch "$BASE/rtk.conf.example" "$ETC/rtk.conf"
chmod 600 "$ETC/rtk.conf"

say "установлено: $($BIN version)"
say "дальше: rtk setup  (создайте бота у @BotFather, введите токен, привяжите владельца; демон запустится сам)"
