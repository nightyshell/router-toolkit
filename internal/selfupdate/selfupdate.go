// Package selfupdate — обновление rtk из релизов GitHub (включая предрелизы, как install.sh): проверка новейшей
// версии, скачивание сборки под архитектуру роутера, сверка с SHA256SUMS, проверка свободного места, замена
// бинарника с сохранением копии и перезапуск демона отдельным процессом с проверкой запуска и откатом.
package selfupdate

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// DefaultRepo — откуда берутся релизы.
const DefaultRepo = "nightyshell/router-toolkit"

// API и сайт GitHub (в тестах подменяются).
var (
	APIBase  = "https://api.github.com"
	SiteBase = "https://github.com"
)

// Release — релиз GitHub.
type Release struct {
	Tag        string
	Notes      string // описание релиза (может быть пустым, если API недоступен)
	Prerelease bool
}

func get(ctx context.Context, hc *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "rtk-self-update")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

var tagRe = regexp.MustCompile(`/releases/tag/([^"'<>?#\s]+)`)

// Latest — новейший релиз, предрелизы включены (releases/latest их не видит). Запасной путь — страница релизов.
func Latest(ctx context.Context, hc *http.Client, repo string) (Release, error) {
	resp, err := get(ctx, hc, APIBase+"/repos/"+repo+"/releases?per_page=5")
	if err == nil {
		defer resp.Body.Close()
		var list []struct {
			Tag   string `json:"tag_name"`
			Body  string `json:"body"`
			Draft bool   `json:"draft"`
			Pre   bool   `json:"prerelease"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list) == nil {
			for _, r := range list {
				if !r.Draft && r.Tag != "" {
					return Release{Tag: r.Tag, Notes: r.Body, Prerelease: r.Pre}, nil
				}
			}
		}
	}
	// лимит API (60 запросов в час с адреса) — берём страницу релизов
	resp, err2 := get(ctx, hc, SiteBase+"/"+repo+"/releases.atom")
	if err2 != nil {
		resp, err2 = get(ctx, hc, SiteBase+"/"+repo+"/releases")
	}
	if err2 != nil {
		if err != nil {
			return Release{}, err
		}
		return Release{}, err2
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if m := tagRe.FindSubmatch(b); m != nil {
		return Release{Tag: string(m[1]), Prerelease: strings.Contains(string(m[1]), "-")}, nil
	}
	return Release{}, errors.New("не удалось узнать новейшую версию")
}

func parseVer(v string) (nums []int, suffix string, ok bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	core, suffix, _ := strings.Cut(v, "-")
	for _, p := range strings.Split(core, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, "", false
		}
		nums = append(nums, n)
	}
	return nums, suffix, len(nums) > 0
}

// Newer — тег latest новее текущей версии cur. Версии вида v0.1.16-dev, v0.1.15.1-dev; суффикс не сравнивается.
// Если текущая версия не разобрана (сборка «dev»), новее любая другая.
func Newer(cur, latest string) bool {
	a, _, ok1 := parseVer(cur)
	b, _, ok2 := parseVer(latest)
	if !ok2 {
		return false
	}
	if !ok1 {
		return strings.TrimPrefix(cur, "v") != strings.TrimPrefix(latest, "v")
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return y > x
		}
	}
	return false
}

// Asset — имя сборки в релизе (rtk-<Asset>.gz) для архитектуры этого процесса.
func Asset() (string, error) {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64-k3.10", nil
	case "mipsle":
		return "mipselsf-k3.4", nil
	case "mips":
		return "mipssf-k3.4", nil
	case "arm":
		return "armv7sf-k3.2", nil
	case "amd64":
		return "x64-k3.2", nil
	}
	return "", fmt.Errorf("для архитектуры %s нет готовой сборки", runtime.GOARCH)
}

// Snippet — начало описания релиза для экрана бота: без разметки Markdown, не длиннее n символов.
func Snippet(notes string, n int) string {
	r := strings.NewReplacer("**", "", "`", "", "__", "", "\r", "")
	s := strings.TrimSpace(r.Replace(notes))
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#"))
		if l != "" {
			out = append(out, l)
		}
	}
	s = strings.Join(out, "\n")
	if rs := []rune(s); len(rs) > n {
		s = string(rs[:n]) + "…"
	}
	return s
}

func parseSums(b []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 2 {
			m[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
		}
	}
	return m
}

// Options — параметры замены бинарника.
type Options struct {
	Repo string // по умолчанию DefaultRepo
	Tag  string // версия, например v0.1.17-dev
	Bin  string // путь к бинарнику (по умолчанию /opt/bin/rtk)
	Log  func(string)
}

func (o *Options) logf(f string, a ...any) {
	if o.Log != nil {
		o.Log(fmt.Sprintf(f, a...))
	}
}

// FreeBytes — свободное место на файловой системе каталога dir.
func FreeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// BackupPath — где лежит копия прежнего бинарника.
func BackupPath(bin string) string { return bin + ".bak" }

// Replace скачивает сборку выпуска o.Tag, сверяет SHA256SUMS, проверяет место, запускает новый бинарник
// (`version`) и подменяет им o.Bin (атомарно: прежний остаётся как o.Bin+".bak"). Перезапуск демона — Restart.
func Replace(ctx context.Context, hc *http.Client, o Options) error {
	if o.Repo == "" {
		o.Repo = DefaultRepo
	}
	if o.Bin == "" {
		o.Bin = "/opt/bin/rtk"
	}
	if o.Tag == "" {
		return errors.New("не задана версия")
	}
	asset, err := Asset()
	if err != nil {
		return err
	}
	base := SiteBase + "/" + o.Repo + "/releases/download/" + o.Tag + "/"
	name := "rtk-" + asset + ".gz"

	o.logf("проверяю контрольные суммы %s", o.Tag)
	resp, err := get(ctx, hc, base+"SHA256SUMS")
	if err != nil {
		return fmt.Errorf("в релизе %s нет SHA256SUMS: %w", o.Tag, err)
	}
	sb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	want := parseSums(sb)[name]
	if want == "" {
		return fmt.Errorf("в релизе %s нет сборки %s (или её суммы)", o.Tag, name)
	}

	resp, err = get(ctx, hc, base+name)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Если o.Bin — симлинк (например, бинарник перенесён на USB APPS), подменяем реальный файл,
	// чтобы временный файл и резервная копия .bak оставались на ТОМ ЖЕ устройстве (без EXDEV).
	linkPath := o.Bin
	realBin := o.Bin
	if r, err := filepath.EvalSymlinks(o.Bin); err == nil && r != "" {
		realBin = r
	}
	dir := filepath.Dir(realBin)
	newPath, bak := realBin+".new", BackupPath(realBin)
	os.Remove(newPath)
	// место: распакованный бинарник в 2,4–2,9 раза больше архива; копия прежнего — жёсткая ссылка (места не берёт).
	// Запас небольшой: если не хватит, запись остановится с «нет места» и недописанный файл будет удалён.
	need := uint64(resp.ContentLength)*5/2 + 1<<20
	if resp.ContentLength <= 0 {
		need = 24 << 20
	}
	free, err := FreeBytes(dir)
	if err != nil {
		return fmt.Errorf("свободное место в %s: %w", dir, err)
	}
	if free < need {
		if _, e := os.Stat(bak); e == nil { // старая копия занимает место, а работает текущий бинарник
			os.Remove(bak)
			free, _ = FreeBytes(dir)
		}
	}
	relocated := false
	if free < need {
		// Внутренняя память переполнена: ищем USB-раздел APPS/RTK и переносим бинарник туда с симлинком /opt/bin/rtk.
		for _, cand := range []string{"/tmp/mnt/APPS/rtk", "/tmp/mnt/RTK/apps/rtk", "/tmp/mnt/RTKUTIL/rtk"} {
			parent := filepath.Dir(cand)
			root := "/tmp/mnt/" + strings.SplitN(strings.TrimPrefix(cand, "/tmp/mnt/"), "/", 2)[0]
			if st, e := os.Stat(parent); e == nil && st.IsDir() && rlog.IsMountPoint(root) {
				if uf, e := FreeBytes(parent); e == nil && uf >= need {
					if os.MkdirAll(cand, 0o755) == nil {
						realBin = filepath.Join(cand, filepath.Base(linkPath))
						dir = cand
						newPath, bak = realBin+".new", BackupPath(realBin)
						free = uf
						relocated = true
						o.logf("на %s мало места — переношу бинарник на USB: %s", filepath.Dir(linkPath), realBin)
						break
					}
				}
			}
		}
	}
	if free < need {
		return fmt.Errorf("мало места в %s: свободно %d МБ, нужно около %d МБ (подключите USB-раздел APPS)", dir, free>>20, need>>20)
	}
	o.logf("скачиваю %s (%d КБ), свободно %d МБ", name, resp.ContentLength>>10, free>>20)

	h := sha256.New()
	tee := io.TeeReader(resp.Body, h)
	zr, err := gzip.NewReader(tee)
	if err != nil {
		return fmt.Errorf("архив повреждён: %w", err)
	}
	f, err := os.OpenFile(newPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(zr, 80<<20))
	if err == nil {
		_, err = io.Copy(io.Discard, tee) // дочитать хвост, чтобы сумма была полной
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(newPath)
		return fmt.Errorf("скачивание: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(newPath)
		return fmt.Errorf("контрольная сумма %s не совпала (ожидалась %s, получена %s)", name, want, got)
	}
	o.logf("контрольная сумма сошлась")

	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, newPath, "version").Output()
	got := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "rtk"))
	if err != nil || strings.TrimPrefix(got, "v") != strings.TrimPrefix(o.Tag, "v") {
		os.Remove(newPath)
		if err != nil {
			return fmt.Errorf("новый бинарник не запускается: %w", err)
		}
		return fmt.Errorf("новый бинарник сообщает версию %q, ожидалась %s", got, o.Tag)
	}
	o.logf("новый бинарник запускается: %s", got)

	os.Remove(bak)
	if relocated {
		// Переезд на USB: переносим новый бинарник на USB и ставим симлинк на месте linkPath.
		if err := os.Rename(newPath, realBin); err != nil {
			os.Remove(newPath)
			return fmt.Errorf("не удалось разместить бинарник на USB: %w", err)
		}
		tmpLink := linkPath + ".link"
		os.Remove(tmpLink)
		if err := os.Symlink(realBin, tmpLink); err != nil {
			return fmt.Errorf("симлинк %s → %s: %w", linkPath, realBin, err)
		}
		if err := os.Rename(tmpLink, linkPath); err != nil {
			os.Remove(tmpLink)
			return fmt.Errorf("подмена симлинка %s: %w", linkPath, err)
		}
	} else {
		if err := os.Link(realBin, bak); err != nil { // нет жёстких ссылок — переименуем (короткое окно без файла)
			if err := os.Rename(realBin, bak); err != nil {
				os.Remove(newPath)
				return fmt.Errorf("не удалось сохранить копию прежней версии: %w", err)
			}
		}
		if err := os.Rename(newPath, realBin); err != nil {
			os.Rename(bak, realBin)
			os.Remove(newPath)
			return fmt.Errorf("не удалось подменить бинарник: %w", err)
		}
	}
	o.logf("бинарник заменён, прежний сохранён: %s", bak)
	return nil
}

// RestartOptions — перезапуск демона отдельным процессом.
type RestartOptions struct {
	Bin    string // /opt/bin/rtk
	Init   string // /opt/etc/init.d/S99rtk
	Ready  string // ready-файл бота (появляется, когда бот подключился к Telegram); "" — не проверять
	Dir    string // каталог для скрипта, отметки, журнала и результата (/opt/tmp)
	NewTag string
	Delay  time.Duration
	Settle time.Duration // сколько ждать признаков жизни нового демона
}

// ResultFile — сюда скрипт пишет итог отката; демон после старта сообщает о нём в бот и удаляет файл.
func ResultFile(dir string) string { return filepath.Join(dir, "rtk-selfupdate.result") }

// LogFile — журнал перезапуска.
func LogFile(dir string) string { return filepath.Join(dir, "rtk-selfupdate.log") }

const script = `#!/bin/sh
# Перезапуск rtk после обновления: старт, проверка, при неудаче — откат на сохранённую копию.
trap '' HUP
BIN="$1"; INIT="$2"; READY="$3"; RES="$4"; NEWTAG="$5"; DELAY="$6"; SETTLE="$7"; MARK="$8"
log() { echo "$(date '+%F %T') $*"; }
daemon_alive() {
  for pf in /tmp/rtk-run/rtk-daemon.pid /opt/var/run/rtk-daemon.pid; do
    if [ -f "$pf" ]; then
      p=$(head -n 1 "$pf" 2>/dev/null)
      if [ -n "$p" ] && [ -r "/proc/$p/cmdline" ] && tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null | grep -q 'daemon'; then
        return 0
      fi
    fi
  done
  ps 2>/dev/null | grep -q '[r]tk.*daemon'
}
rm -f "$RES"
sleep "$DELAY"
touch "$MARK"; sleep 1
log "перезапускаю демон ($NEWTAG)"
"$INIT" restart </dev/null >/dev/null 2>&1
ok=0; i=0; max=$((SETTLE / 2))
while [ "$i" -lt "$max" ]; do
  sleep 2; i=$((i + 1))
  if ! daemon_alive; then log "демон не работает"; break; fi
  if [ -n "$READY" ] && [ -f "$READY" ] && [ "$READY" -nt "$MARK" ]; then log "бот подключился к Telegram"; ok=1; break; fi
done
if [ "$ok" = 0 ] && [ "$i" -ge "$max" ] && daemon_alive; then
  log "демон работает, но бот не подключился за ${SETTLE} с (возможно, нет связи с Telegram) — оставляю новую версию"
  ok=1
fi
if [ "$ok" = 1 ]; then log "готово"; rm -f "$MARK"; exit 0; fi
log "новая версия не запустилась — откат"
"$INIT" stop </dev/null >/dev/null 2>&1
if [ -f "$BIN.bak" ]; then mv -f "$BIN.bak" "$BIN"; else log "копии $BIN.bak нет"; fi
"$INIT" start </dev/null >/dev/null 2>&1
echo "rollback $NEWTAG" > "$RES"
rm -f "$MARK"
log "прежняя версия возвращена"
`

// Restart запускает скрипт перезапуска в отдельной сессии (переживает остановку демона и закрытие ssh-сеанса).
func Restart(o RestartOptions) error {
	if o.Dir == "" {
		o.Dir = "/opt/tmp"
	}
	if o.Init == "" {
		o.Init = "/opt/etc/init.d/S99rtk"
	}
	if o.Delay == 0 {
		o.Delay = 3 * time.Second
	}
	if o.Settle == 0 {
		o.Settle = 120 * time.Second
	}
	if _, err := os.Stat(o.Init); err != nil {
		return fmt.Errorf("нет init-скрипта %s: перезапустите rtk вручную", o.Init)
	}
	sp := filepath.Join(o.Dir, "rtk-selfupdate.sh")
	if err := os.WriteFile(sp, []byte(script), 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(LogFile(o.Dir), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	cmd := exec.Command("/bin/sh", sp, o.Bin, o.Init, o.Ready, ResultFile(o.Dir), o.NewTag,
		strconv.Itoa(int(o.Delay/time.Second)), strconv.Itoa(int(o.Settle/time.Second)), filepath.Join(o.Dir, "rtk-selfupdate.mark"))
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

// TakeResult читает и удаляет файл итога отката ("" — отката не было).
func TakeResult(dir string) string {
	p := ResultFile(dir)
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	os.Remove(p)
	return strings.TrimSpace(string(b))
}
