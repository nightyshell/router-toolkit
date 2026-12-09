#!/bin/sh
# Собирает .ipk для opkg без SDK Entware (ipk = ar-архив: debian-binary, control.tar.gz, data.tar.gz).
# Использование: scripts/build-ipk.sh <версия> [entware-arch ...]
set -eu
cd "$(dirname "$0")/.."
VER=${1:-0.0.1}; shift || true
for EARCH in ${*:-aarch64-k3.10 mipselsf-k3.4}; do
  case "$EARCH" in
    aarch64-k3.10) PARCH=aarch64-3.10 ;;
    mipselsf-k3.4) PARCH=mipsel-3.4 ;;
    mipssf-k3.4)   PARCH=mips-3.4 ;;
    *) echo "нет маппинга для $EARCH"; exit 1 ;;
  esac
  [ -x "artifacts/$EARCH/rtk" ] || ./scripts/build.sh "$EARCH"
  W=$(mktemp -d)
  mkdir -p "$W/data/opt/bin" "$W/data/opt/etc/init.d" "$W/data/opt/etc/ndm/netfilter.d" "$W/data/opt/etc/rtk" "$W/control"
  cp "artifacts/$EARCH/rtk" "$W/data/opt/bin/rtk"
  cp packaging/init.d/S99rtk "$W/data/opt/etc/init.d/"
  cp packaging/ndm/50-rtk-netfilter.sh "$W/data/opt/etc/ndm/netfilter.d/50-rtk.sh"
  cp packaging/rtk.conf.example "$W/data/opt/etc/rtk/rtk.conf"
  SIZE=$(du -sb "$W/data" | cut -f1)
  cat > "$W/control/control" <<EOC
Package: rtk
Version: $VER
Architecture: $PARCH
Maintainer: nightyshell
Installed-Size: $SIZE
Description: router toolkit: Telegram-бот, накопители, удалённый доступ, диагностика
EOC
  echo /opt/etc/rtk/rtk.conf > "$W/control/conffiles"
  ( cd "$W/control" && tar --owner=0 --group=0 -czf ../control.tar.gz . )
  ( cd "$W/data" && tar --owner=0 --group=0 -czf ../data.tar.gz . )
  echo 2.0 > "$W/debian-binary"
  mkdir -p release
  # opkg Entware принимает ipk как tar.gz или ar; используем tar.gz, как в пакетах bin.entware.net
  ( cd "$W" && tar --owner=0 --group=0 -czf "$OLDPWD/release/rtk_${VER}_${PARCH}.ipk" ./debian-binary ./control.tar.gz ./data.tar.gz )
  rm -rf "$W"
  ls -la "release/rtk_${VER}_${PARCH}.ipk"
done
