#!/bin/sh
# Каталог релиза: rtk-<arch>.gz + SHA256SUMS + init/hook/конфиг + install.sh.
# Если указаны архитектуры, в release/ попадают только они (без старых артефактов).
set -eu
cd "$(dirname "$0")/.."
./scripts/build.sh "$@"
rm -rf release && mkdir release
if [ "$#" -gt 0 ]; then
  for a in "$@"; do
    [ -x "artifacts/$a/rtk" ] || { echo "нет artifacts/$a/rtk"; exit 1; }
    gzip -9nc "artifacts/$a/rtk" > "release/rtk-$a.gz"
  done
else
  for d in artifacts/*/; do
    a=$(basename "$d")
    gzip -9nc "$d/rtk" > "release/rtk-$a.gz"
  done
fi
cp packaging/init.d/S99rtk packaging/ndm/50-rtk-netfilter.sh packaging/rtk.conf.example scripts/install.sh release/
( cd release && sha256sum rtk-*.gz S99rtk 50-rtk-netfilter.sh rtk.conf.example install.sh > SHA256SUMS )  # итоговый файл — scripts/sums.sh
ls -la release
