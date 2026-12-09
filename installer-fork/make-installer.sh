#!/bin/sh
# Собирает «Entware + rtk» установщик для команды прошивки Keenetic:
#   opkg disk storage:/ https://github.com/nightyshell/router-toolkit/releases/download/<тег>/aarch64-installer-rtk.tar.gz
# Как устроен официальный установщик (проверено распаковкой 2026-12-03):
# архив кладётся в /opt, прошивка запускает /opt/etc/init.d/doinstall, тот — /opt/bin/install,
# который ставит базовые пакеты (opkg, dropbear, busybox...) и в конце удаляет себя.
# Мы вставляем шаг "[6/6] rtk" перед самоудалением; остальное не меняем.
# ВНИМАНИЕ: при обновлении официального установщика скрипт нужно перезапустить.
set -eu
cd "$(dirname "$0")"
REPO=${RTK_REPO:-nightyshell/router-toolkit}
for pair in "aarch64-k3.10 aarch64-installer.tar.gz" "mipselsf-k3.4 mipsel-installer.tar.gz"; do
  set -- $pair; EA=$1; F=$2
  W=$(mktemp -d)
  curl -fsSL "https://bin.entware.net/$EA/installer/$F" -o "$W/orig.tgz"
  mkdir "$W/x" && tar xzf "$W/orig.tgz" -C "$W/x"
  INST="$W/x/bin/install"
  grep -q 'rm /opt/etc/init.d/doinstall' "$INST" || { echo "структура установщика $EA изменилась — проверьте вручную"; exit 1; }
  awk -v repo="$REPO" '
    /^rm \/opt\/etc\/init.d\/doinstall/ && !done {
      print "logger -t installer \"[6/6] Установка rtk (router toolkit)...\""
      print "if opkg install curl ca-bundle >/dev/null 2>&1 && \\"
      print "   /opt/bin/curl -fsSL https://raw.githubusercontent.com/" repo "/main/scripts/install.sh | /opt/bin/sh >/dev/null 2>&1; then"
      print "  logger -t installer \"Info: rtk установлен: /opt/bin/rtk, конфиг /opt/etc/rtk/rtk.conf\""
      print "else"
      print "  logger -t installer \"Warning: rtk не установлен (сеть?). Entware работает; повторите install.sh вручную.\""
      print "fi"
      done=1
    }
    { print }' "$INST" > "$INST.new" && mv "$INST.new" "$INST" && chmod 775 "$INST"
  mkdir -p out-installer
  # пути без "./", как в оригинальном архиве
  ( cd "$W/x" && tar --owner=0 --group=0 -czf "$OLDPWD/out-installer/${F%.tar.gz}-rtk.tar.gz" $(ls -A) )
  rm -rf "$W"
  ls -la "out-installer/${F%.tar.gz}-rtk.tar.gz"
done
