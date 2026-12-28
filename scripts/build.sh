#!/bin/sh
# Кросс-сборка rtk под все архитектуры Entware из таблицы ниже.
# Использование: scripts/build.sh [entware-arch ...]   (TAGS="no_warp" scripts/build.sh)
# Добавить архитектуру = добавить строку в TARGETS (см. docs/DEVELOPMENT.md).
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}
OUT=${OUT:-artifacts}
TAGS=${TAGS:-}
# Короткий список изменений для уведомления об обновлении (dev-сборки и запасной вариант):
# последние 5 тем коммитов через «|», в base64 (без пробелов и кавычек). NOTES=... переопределяет.
# Пользователю показывается список изменений по-русски, простыми словами: CHANGES-ru.txt (строка = пункт).
# Темы коммитов пишутся по-английски, поэтому по умолчанию не используются.
if [ -z "${NOTES+x}" ]; then
  if [ -f CHANGES-ru.txt ]; then
    NOTES=$(grep -v '^[[:space:]]*$' CHANGES-ru.txt | head -5 | tr '|' '/' | paste -sd '|' -)
  else
    NOTES=""
  fi
fi
NOTES_B64=$(printf '%s' "$NOTES" | base64 | tr -d '\n')

# entware-arch        GOARCH  доп. env
TARGETS="
aarch64-k3.10        arm64
mipselsf-k3.4        mipsle  GOMIPS=softfloat
mipssf-k3.4          mips    GOMIPS=softfloat
armv7sf-k3.2         arm     GOARM=7
x64-k3.2             amd64
"

want="$*"
echo "$TARGETS" | while read -r earch goarch extra; do
  [ -z "$earch" ] && continue
  if [ -n "$want" ] && ! echo " $want " | grep -q " $earch "; then continue; fi
  mkdir -p "$OUT/$earch"
  echo ">> $earch: GOARCH=$goarch $extra tags='$TAGS'"
  env CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" $extra \
    go build -trimpath -tags "$TAGS" \
      -ldflags "-s -w -buildid= -X main.version=$VERSION -X main.changeNotes=$NOTES_B64" \
      -o "$OUT/$earch/rtk" ./cmd/rtk
  printf '   %s: %s байт, gzip -9: %s байт\n' "$OUT/$earch/rtk" \
    "$(stat -c%s "$OUT/$earch/rtk")" "$(gzip -9c "$OUT/$earch/rtk" | wc -c)"
done
