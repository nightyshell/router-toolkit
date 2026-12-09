#!/bin/sh
# SHA256SUMS для всех файлов релиза (бинарники, .ipk, init/hook/конфиг, install.sh, установщики Entware).
# install.sh сверяет по этому файлу всё, что скачивает. Запускать последним, после release.sh, build-ipk.sh и make-installer.sh.
set -eu
cd "$(dirname "$0")/../release"
rm -f SHA256SUMS
sha256sum $(ls | sort) > SHA256SUMS
cat SHA256SUMS
