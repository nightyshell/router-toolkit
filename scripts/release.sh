#!/bin/sh
# Каталог релиза: rtk-<arch>.gz + SHA256SUMS + init/hook/конфиг + install.sh.
# Загрузка в GitHub Release — вручную или `gh release upload` (не автоматизировано).
set -eu
cd "$(dirname "$0")/.."
./scripts/build.sh "$@"
rm -rf release && mkdir release
for d in artifacts/*/; do a=$(basename "$d"); gzip -9nc "$d/rtk" > "release/rtk-$a.gz"; done
cp packaging/init.d/S99rtk packaging/ndm/50-rtk-netfilter.sh packaging/rtk.conf.example scripts/install.sh release/
( cd release && sha256sum rtk-*.gz > SHA256SUMS )
ls -la release
