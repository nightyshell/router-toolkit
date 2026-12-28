// Package apps: каталог сторонних приложений Entware в один клик
// (z2k, nfqws2, awg-manager, firc, magitrickle, sing-box).
//
// Перед установкой проверяет свободное место и объём RAM, при нехватке места на /opt (или для тяжёлых
// пакетов) переносит файлы приложения на USB-раздел (роль «util», метка RTKUTIL) с симлинками в /opt
// и ставит хук ожидания монтирования USB при загрузке роутера (S05rtk-wait-usb + fs.d).
package appcat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// App — карточка приложения в каталоге.
type App struct {
	ID             string   // короткий идентификатор: z2k, nfqws2, awg-manager, firc, magitrickle, sing-box
	Name           string   // название для пользователя
	Desc           string   // короткое описание
	RepoFile       string   // имя файла в /opt/etc/opkg/ (если нужен сторонний репозиторий)
	RepoLine       string   // строка src/gz ... (пусто, если ставится скриптом или из стандартного Entware)
	RepoScript     string   // URL скрипта добавления репозитория (например, magitrickle)
	InstallScript  string   // URL скрипта установки (для z2k, если не пакет opkg)
	Pkg            string   // основное имя пакета opkg (пусто для z2k)
	AltPkgs        []string // запасные имена пакета opkg (например, sing-box-go / sing-box)
	Deps           []string // обязательные пакеты opkg до установки
	EstDiskMB      uint64   // примерный размер на диске, МиБ
	MinRAMMB       int      // минимальная RAM роутера, МиБ (ниже — установка запрещена)
	RecRAMMB       int      // рекомендуемая RAM, МиБ (ниже — предупреждение)
	Heavy          bool     // тяжёлый пакет: по умолчанию предлагается размещать на USB
	NeedsComponent string   // требуемый компонент прошивки KeeneticOS
	Paths          []string // пути относительно корня (без ведущего /), переносимые на USB
	InitNames      []string // имена скриптов в /opt/etc/init.d/ (без префикса Sxx)
	Conflicts      []string // приложения, с которыми нельзя ставить вместе (взаимно)
	PreLink        []string // каталоги, которые можно заранее сделать симлинками на USB (установщик пишет сквозь них)
	Unverified     string   // что не проверено на реальном роутере
}

// Catalog — встроенный каталог приложений в один клик.
var Catalog = []App{
	{
		ID:             "z2k",
		Name:           "z2k (zapret2)",
		Desc:           "Инструментарий на базе zapret2 с автоподбором стратегий и веб-панелью",
		InstallScript:  "https://raw.githubusercontent.com/necronicle/z2k/z2k-enhanced/z2k.sh",
		Deps:           []string{"libcurl", "curl", "coreutils-sort", "grep", "gzip", "ipset", "iptables", "kmod_ndms", "xtables-addons_legacy", "openssl-util"},
		EstDiskMB:      12,
		MinRAMMB:       128,
		RecRAMMB:       256,
		Heavy:          true,
		NeedsComponent: "Модули ядра подсистемы Netfilter",
		Paths: []string{"opt/zapret2", "opt/etc/zapret2", "opt/sbin/z2k-detect", "opt/sbin/z2k-rt-proxy",
			"opt/sbin/z2k-warpd", "opt/sbin/z2k-usque", "opt/sbin/tg-mtproxy-client"},
		PreLink:   []string{"opt/zapret2"},
		InitNames: []string{"zapret2", "z2k"},
		Conflicts: []string{"nfqws2"}, // z2k запускает свой nfqws2 и правила очереди netfilter
	},
	{
		ID:             "nfqws2",
		Conflicts:      []string{"z2k"},
		Name:           "nfqws2-keenetic",
		Desc:           "Лёгкий обработчик очереди NFQUEUE для модификации пакетов (C)",
		RepoFile:       "nfqws2-keenetic.conf",
		RepoLine:       "src/gz nfqws2-keenetic https://nfqws.github.io/nfqws2-keenetic/all",
		Pkg:            "nfqws2-keenetic",
		Deps:           []string{"ca-certificates", "wget-ssl"},
		EstDiskMB:      4,
		MinRAMMB:       128,
		RecRAMMB:       128,
		Heavy:          false,
		NeedsComponent: "Модули ядра подсистемы Netfilter",
		Paths:          []string{"opt/usr/bin/nfqws2", "opt/etc/nfqws2", "opt/usr/share/nfqws2"},
		PreLink:        []string{"opt/usr/share/nfqws2"}, // только каталог данных пакета; бинарники и /opt/etc — нет
		InitNames:      []string{"nfqws2", "nfqws2-keenetic"},
		Unverified:     "установка из репозитория all на конкретной прошивке 5.1",
	},
	{
		ID:             "awg-manager",
		Name:           "AWG Manager",
		Desc:           "Веб-панель (порт 2222) для AmneziaWG и Sing-box туннелей",
		RepoFile:       "hoaxisr.conf",
		RepoLine:       "src/gz hoaxisr http://repo.hoaxisr.ru/%s", // %s → aarch64-k3.10 / mipsel-k3.4
		Pkg:            "awg-manager",
		EstDiskMB:      14,
		MinRAMMB:       128,
		RecRAMMB:       256,
		Heavy:          true,
		NeedsComponent: "WireGuard VPN",
		Paths:          []string{"opt/bin/awg-manager", "opt/etc/awg-manager", "opt/share/awg-manager"},
		PreLink:        []string{"opt/share/awg-manager"}, // только каталог данных пакета; бинарники и /opt/etc — нет
		InitNames:      []string{"awg-manager"},
		Unverified:     "архитектурный суффикс repo.hoaxisr.ru и список путей при переносе на USB",
	},
	{
		ID:             "firc",
		Name:           "firc",
		Desc:           "Точечная маршрутизация доменов в туннели (быстрый форк на C)",
		RepoFile:       "hoaxisr.conf",
		RepoLine:       "src/gz hoaxisr http://repo.hoaxisr.ru/%s",
		Pkg:            "firc",
		EstDiskMB:      4,
		MinRAMMB:       128,
		RecRAMMB:       128,
		Heavy:          false,
		NeedsComponent: "Модули ядра подсистемы Netfilter",
		Paths:          []string{"opt/bin/firc", "opt/etc/firc", "opt/share/firc"},
		PreLink:        []string{"opt/share/firc"}, // только каталог данных пакета; бинарники и /opt/etc — нет
		InitNames:      []string{"firc"},
		Unverified:     "установка пакета firc из repo.hoaxisr.ru на 5.1",
	},
	{
		ID:             "magitrickle",
		Name:           "MagiTrickle",
		Desc:           "Маршрутизация трафика по доменам через DNS-прокси и ipset (Go)",
		RepoFile:       "magitrickle.conf",
		RepoScript:     "http://bin.magitrickle.dev/packages/add_repo.sh",
		Pkg:            "magitrickle",
		EstDiskMB:      16,
		MinRAMMB:       128,
		RecRAMMB:       256,
		Heavy:          true,
		NeedsComponent: "Модули ядра подсистемы Netfilter",
		Paths:          []string{"opt/bin/magitrickle", "opt/etc/magitrickle", "opt/var/lib/magitrickle"},
		InitNames:      []string{"magitrickle"},
		Unverified:     "формат add_repo.sh и работа на 128 МБ RAM (на 128 МБ лучше firc)",
	},
	{
		ID:             "sing-box",
		Name:           "sing-box",
		Desc:           "Универсальный прокси-клиент (VLESS, Hysteria2, Trojan, TUN)",
		Pkg:            "sing-box-go",
		AltPkgs:        []string{"sing-box"},
		EstDiskMB:      28,
		MinRAMMB:       256,
		RecRAMMB:       256,
		Heavy:          true,
		NeedsComponent: "Модули ядра подсистемы Netfilter (для TUN)",
		Paths:          []string{"opt/bin/sing-box", "opt/usr/bin/sing-box", "opt/etc/sing-box"},
		InitNames:      []string{"sing-box"},
		Unverified:     "точное имя пакета в текущем индексе Entware (sing-box-go или sing-box)",
	},
}

// Find ищет приложение по ID.
func Find(id string) (App, bool) {
	for _, a := range Catalog {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

// CheckResult — результат проверки места и RAM перед установкой.
type CheckResult struct {
	OK          bool
	UseUSB      bool     // рекомендуем/вынуждены переносить на USB
	Errors      []string // блокирующие причины
	Warnings    []string // предупреждения (установка возможна)
	NeedBytes   uint64
	TargetAvail uint64
}

// Check проверяет место на /opt и USB и объём RAM роутера (ramMB; 0 — не определена).
func Check(a App, optAvail, usbAvail uint64, ramMB int) CheckResult {
	const margin = 4 << 20
	need := (a.EstDiskMB << 20) + margin
	r := CheckResult{OK: true, NeedBytes: need}

	if ramMB > 0 {
		if ramMB < a.MinRAMMB {
			r.OK = false
			r.Errors = append(r.Errors, fmt.Sprintf("мало RAM: %d МБ, а %s требует минимум %d МБ", ramMB, a.Name, a.MinRAMMB))
		} else if ramMB < a.RecRAMMB {
			r.Warnings = append(r.Warnings, fmt.Sprintf("RAM %d МБ меньше рекомендуемых %d МБ — нагрузка может быть высокой", ramMB, a.RecRAMMB))
		}
	}

	if a.NeedsComponent != "" {
		r.Warnings = append(r.Warnings, "нужен компонент KeeneticOS: «"+a.NeedsComponent+"»")
	}

	// Выбор места: тяжёлые приложения или нехватка места на /opt → USB.
	if usbAvail >= need && (a.Heavy || optAvail < need) {
		r.UseUSB = true
		r.TargetAvail = usbAvail
		if optAvail < need {
			r.Warnings = append(r.Warnings, "во встроенной памяти мало места — приложение будет перенесено на USB с симлинками")
		}
		return r
	}
	if optAvail >= need {
		r.TargetAvail = optAvail
		if a.Heavy && usbAvail == 0 {
			r.Warnings = append(r.Warnings, "тяжёлое приложение ставится во встроенную память (USB-раздел не найден)")
		}
		return r
	}
	r.OK = false
	r.TargetAvail = optAvail
	if usbAvail > 0 {
		r.Errors = append(r.Errors, fmt.Sprintf("мало места: нужно ~%d МБ, свободно во встроенной памяти %d МБ, на USB %d МБ",
			need>>20, optAvail>>20, usbAvail>>20))
	} else {
		r.Errors = append(r.Errors, fmt.Sprintf("мало места во встроенной памяти: нужно ~%d МБ, свободно %d МБ (подключите USB-накопитель)",
			need>>20, optAvail>>20))
	}
	return r
}

// EntwareRepoArch переводит архитектуру opkg/GOARCH в суффикс репозитория (aarch64-k3.10, mipsel-k3.4, mips-k3.4).
func EntwareRepoArch(opkgArchOut, goarch string) string {
	for _, l := range strings.Split(opkgArchOut, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && strings.HasSuffix(f[1], "_kn") {
			s := strings.TrimSuffix(f[1], "_kn")
			return strings.Replace(s, "-", "-k", 1)
		}
	}
	switch goarch {
	case "arm64":
		return "aarch64-k3.10"
	case "mipsle":
		return "mipsel-k3.4"
	case "mips":
		return "mips-k3.4"
	}
	return "aarch64-k3.10"
}

// EnsureRepo добавляет конфигурацию стороннего репозитория opkg (если её ещё нет).
func EnsureRepo(root string, a App, repoArch string) (string, error) {
	if a.RepoFile == "" || a.RepoLine == "" {
		return "", nil
	}
	dir := filepath.Join(root, "opt/etc/opkg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	line := a.RepoLine
	if strings.Contains(line, "%s") {
		line = fmt.Sprintf(line, repoArch)
	}
	// Не дублируем источник, если он уже есть в любом *.conf
	existing, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	urlPart := ""
	if f := strings.Fields(line); len(f) >= 3 {
		urlPart = f[2]
	}
	for _, p := range existing {
		if b, err := os.ReadFile(p); err == nil && urlPart != "" && strings.Contains(string(b), urlPart) {
			return p, nil
		}
	}
	dst := filepath.Join(dir, a.RepoFile)
	if err := os.WriteFile(dst, []byte(line+"\n"), 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// RelocateToUSB переносит указанные пути приложения из root/<rel> в <usbMount>/rtk-apps/<id>/<rel>
// и оставляет симлинки на прежних местах. Идемпотентно: уже перенесённые симлинки пропускаются.
func RelocateToUSB(root, usbMount, appID string, relPaths []string) (moved int, err error) {
	base := filepath.Join(usbMount, "rtk-apps", appID)
	for _, rel := range relPaths {
		rel = strings.TrimPrefix(rel, "/")
		src := filepath.Join(root, rel)
		st, err := os.Lstat(src)
		if err != nil {
			continue // путь не существует
		}
		if st.Mode()&os.ModeSymlink != 0 {
			continue // уже симлинк
		}
		dst := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return moved, err
		}
		// прежняя копия на USB (если была) — убрать, чтобы не смешивать со старыми файлами
		if _, err := os.Lstat(dst); err == nil {
			if err := os.RemoveAll(dst); err != nil {
				return moved, fmt.Errorf("очистка %s: %w", dst, err)
			}
		}
		if err := copyPath(src, dst); err != nil {
			_ = os.RemoveAll(dst)
			return moved, fmt.Errorf("перенос %s → %s: %w", src, dst, err)
		}
		// оригинал убираем переименованием: работающий бинарник нельзя перезаписать, но можно переименовать/удалить
		bak := src + ".rtk-moving"
		_ = os.RemoveAll(bak)
		if err := os.Rename(src, bak); err != nil {
			_ = os.RemoveAll(dst)
			return moved, fmt.Errorf("перенос оригинала %s: %w", src, err)
		}
		if err := os.Symlink(dst, src); err != nil {
			_ = os.Rename(bak, src) // откат
			_ = os.RemoveAll(dst)
			return moved, fmt.Errorf("симлинк %s → %s: %w", src, dst, err)
		}
		_ = os.RemoveAll(bak)
		moved++
	}
	return moved, nil
}

func copyPath(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		os.Remove(dst)
		return os.Symlink(t, dst)
	}
	if st.IsDir() {
		if err := os.MkdirAll(dst, st.Mode().Perm()); err != nil {
			return err
		}
		ents, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := copyPath(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	cerr := out.Close()
	if err != nil {
		return err
	}
	return cerr
}

// InstallMountHook создаёт скрипт ожидания USB при загрузке (/opt/etc/init.d/S05rtk-wait-usb)
// и NDM-хук монтирования (/opt/etc/ndm/fs.d/050-rtk-usb-apps.sh), чтобы перенесённые на USB приложения
// стартовали строго ПОСЛЕ монтирования раздела.
func InstallMountHook(root, usbMount string, initNames []string) error {
	initDir := filepath.Join(root, "opt/etc/init.d")
	if err := os.MkdirAll(initDir, 0o755); err != nil {
		return err
	}
	waitScript := fmt.Sprintf(`#!/bin/sh
# Создано rtk: ждём монтирования USB-раздела (%s) до старта перенесённых приложений.
MNT=%q
case "$1" in
  start)
    i=0
    while [ "$i" -lt 45 ]; do
      if [ -d "$MNT/rtk-apps" ]; then
        # KeeneticOS монтирует USB с noexec — программы приложений с USB не запустятся без exec.
        REAL=$(cd -P "$MNT" 2>/dev/null && pwd)
        [ -n "$REAL" ] && mount -o remount,exec "$REAL" 2>/dev/null
        exit 0
      fi
      sleep 1
      i=$((i + 1))
    done
    ;;
esac
exit 0
`, usbMount, usbMount)
	if err := os.WriteFile(filepath.Join(initDir, "S05rtk-wait-usb"), []byte(waitScript), 0o755); err != nil {
		return err
	}

	fsDir := filepath.Join(root, "opt/etc/ndm/fs.d")
	if err := os.MkdirAll(fsDir, 0o755); err != nil {
		return err
	}
	names := strings.Join(initNames, " ")
	fsHook := fmt.Sprintf(`#!/bin/sh
# Создано rtk: при монтировании USB-раздела запустить перенесённые приложения, если они ещё не запущены.
[ "$type" = "mount" ] || exit 0
MNT=%q
[ -d "$MNT/rtk-apps" ] || exit 0
REAL=$(cd -P "$MNT" 2>/dev/null && pwd)
[ -n "$REAL" ] && mount -o remount,exec "$REAL" 2>/dev/null
for name in %s; do
  for s in /opt/etc/init.d/S*"$name"*; do
    [ -x "$s" ] && "$s" start >/dev/null 2>&1 || true
  done
done
exit 0
`, usbMount, names)
	return os.WriteFile(filepath.Join(fsDir, "050-rtk-usb-apps.sh"), []byte(fsHook), 0o755)
}

// RunOp — запуск команды с жёстким таймаутом (подменяется в тестах). Вывод идёт во временный файл в /tmp
// (ОЗУ), а не в канал: установщики запускают демоны (S99…restart, nfqws2), которые наследуют stdout/stderr.
// С каналом cmd.Run ждал бы EOF, пока живы эти демоны, — то есть вечно. С файлом ждём только сам процесс.
// Новые строки файла пересылаются в out и в отчёт о ходе (ReporterOf).
var RunOp = func(ctx context.Context, timeout time.Duration, out io.Writer, name string, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f, err := os.CreateTemp("", "rtk-op-*.log")
	if err != nil {
		return err
	}
	path := f.Name()
	defer os.Remove(path)
	defer f.Close()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.WaitDelay = 5 * time.Second
	rep := ReporterOf(ctx)
	tail := newTailer(path, out, rep)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(tailEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				tail.poll()
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	tail.poll()
	tail.flush()
	if cctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s: не завершилось за %v", filepath.Base(name), timeout)
	}
	return err
}

var tailEvery = 300 * time.Millisecond

// OpkgTmp — временный каталог opkg в ОЗУ (/tmp — tmpfs): .ipk и распаковка не изнашивают флеш.
var OpkgTmp = "/tmp/opkg-tmp"

// opkgRAM запускает opkg install/upgrade с -t OpkgTmp; каталог создаётся заранее и удаляется после.
// Если создать его не вышло — opkg идёт со своим каталогом по умолчанию.
func opkgRAM(ctx context.Context, timeout time.Duration, out io.Writer, args ...string) error {
	if err := os.MkdirAll(OpkgTmp, 0o700); err != nil {
		return RunOp(ctx, timeout, out, "opkg", args...)
	}
	defer os.RemoveAll(OpkgTmp)
	return RunOp(ctx, timeout, out, "opkg", append([]string{"-t", OpkgTmp}, args...)...)
}

// tailer дочитывает файл вывода и отдаёт полные строки в out и в отчёт (последняя непустая строка).
type tailer struct {
	path    string
	off     int64
	partial []byte
	out     io.Writer
	rep     Reporter
}

func newTailer(path string, out io.Writer, rep Reporter) *tailer {
	return &tailer{path: path, out: out, rep: rep}
}

func (t *tailer) poll() {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			t.off += int64(n)
			t.feed(buf[:n])
		}
		if err != nil || n == 0 {
			return
		}
	}
}

func (t *tailer) feed(b []byte) {
	t.partial = append(t.partial, b...)
	for {
		i := strings.IndexAny(string(t.partial), "\n\r")
		if i < 0 {
			if len(t.partial) > 4096 { // очень длинная строка без перевода — не копим бесконечно
				t.line(string(t.partial))
				t.partial = t.partial[:0]
			}
			return
		}
		t.line(string(t.partial[:i]))
		t.partial = t.partial[i+1:]
	}
}

func (t *tailer) flush() {
	if len(t.partial) > 0 {
		t.line(string(t.partial))
		t.partial = nil
	}
}

// ansiRe — управляющие последовательности терминала (цвета, очистка строки); «[1;31m» без ESC тоже:
// ESC иногда теряется по дороге, а остаток выглядит в Telegram мусором.
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b[()][A-Za-z0-9]|\x1b[=>]|\[[0-9;]*m`)

// StripANSI убирает цвета и прочие ESC-последовательности из вывода установщиков.
func StripANSI(s string) string {
	if !strings.ContainsAny(s, "\x1b[") {
		return s
	}
	return strings.ReplaceAll(ansiRe.ReplaceAllString(s, ""), "\x1b", "")
}

func (t *tailer) line(l string) {
	l = StripANSI(l)
	if t.out != nil {
		io.WriteString(t.out, l+"\n")
	}
	if l = strings.TrimSpace(stripANSI(l)); l != "" && t.rep != nil {
		t.rep("", l)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i++; i < len(s) && !(s[i] >= '@' && s[i] <= '~' && s[i] != '['); i++ {
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Reporter — отчёт о ходе: stage — этап (пусто — без смены), line — последняя строка вывода (пусто — без смены).
type Reporter func(stage, line string)

type repKey struct{}

// WithReporter прикрепляет отчёт о ходе к контексту.
func WithReporter(ctx context.Context, r Reporter) context.Context {
	return context.WithValue(ctx, repKey{}, r)
}

// ReporterOf — отчёт из контекста (никогда не nil).
func ReporterOf(ctx context.Context) Reporter {
	if r, ok := ctx.Value(repKey{}).(Reporter); ok && r != nil {
		return r
	}
	return func(string, string) {}
}

// step печатает шаг и сообщает этап.
func step(ctx context.Context, out io.Writer, format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	fmt.Fprintln(out, "▶ "+s)
	ReporterOf(ctx)(s, "")
}

// Одна операция с приложениями за раз: повторное нажатие не запускает вторую установку.
var (
	opMu  sync.Mutex
	opCur string
)

// Busy — какая операция идёт сейчас ("" — никакая).
func Busy() string {
	opMu.Lock()
	defer opMu.Unlock()
	return opCur
}

// Begin занимает слот операции what; занято — ошибка с названием текущей.
func Begin(what string) (func(), error) {
	opMu.Lock()
	defer opMu.Unlock()
	if opCur != "" {
		return nil, fmt.Errorf("уже выполняется: %s — дождитесь окончания", opCur)
	}
	opCur = what
	return func() {
		opMu.Lock()
		opCur = ""
		opMu.Unlock()
	}, nil
}

// PreLinkToUSB до установки создаёт каталоги приложения на USB (<usb>/rtk-apps/<id>/<rel>) и симлинки на
// них в /opt — чтобы установщик сразу писал на USB, а не заполнял встроенную память. Существующие пути не
// трогает (их перенесёт RelocateToUSB после установки). Возвращает число созданных симлинков.
func PreLinkToUSB(root, usbMount, appID string, rels []string) (int, error) {
	n := 0
	for _, rel := range rels {
		rel = strings.TrimPrefix(rel, "/")
		src := filepath.Join(root, rel)
		if dangling(src) {
			os.Remove(src) // ссылка на прежний (пропавший) USB — заменяем свежей
		} else if _, err := os.Lstat(src); err == nil {
			continue
		}
		dst := filepath.Join(usbMount, "rtk-apps", appID, rel)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return n, err
		}
		if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
			return n, err
		}
		if err := os.Symlink(dst, src); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Install устанавливает приложение a; если usbMount != "" — переносит файлы на USB и ставит хук загрузки.
func Install(ctx context.Context, root string, a App, usbMount, repoArch string, out io.Writer) error {
	before := takeSnap(root, a)
	defer recordManifest(root, a, before, usbMount, false)
	if c := ConflictInstalled(root, a); c != "" {
		return fmt.Errorf("%s конфликтует с установленным %s — вместе ставить нельзя, сначала удалите %s", a.Name, c, c)
	}
	if n := removeDangling(root, a); n > 0 {
		fmt.Fprintf(out, "▶ убраны ссылки на пропавший USB: %d\n", n)
	}
	if _, err := EnsureRepo(root, a, repoArch); err != nil {
		return fmt.Errorf("репозиторий: %w", err)
	}
	if a.RepoScript != "" {
		step(ctx, out, "добавляю репозиторий %s", a.RepoScript)
		if err := RunOp(ctx, 2*time.Minute, out, "/bin/sh", "-c", "wget -qO- "+shellQuote(a.RepoScript)+" | sh"); err != nil {
			return fmt.Errorf("добавление репозитория: %w", err)
		}
	}
	step(ctx, out, "opkg update")
	if err := RunOp(ctx, 3*time.Minute, out, "opkg", "update"); err != nil {
		return fmt.Errorf("opkg update: %w", err)
	}
	if len(a.Deps) > 0 {
		step(ctx, out, "зависимости: %s", strings.Join(a.Deps, " "))
		if err := opkgRAM(ctx, 5*time.Minute, out, append([]string{"install"}, a.Deps...)...); err != nil {
			return fmt.Errorf("установка зависимостей: %w", err)
		}
	}
	switch {
	case a.InstallScript != "":
		if usbMount != "" && len(a.PreLink) > 0 {
			if n, err := PreLinkToUSB(root, usbMount, a.ID, a.PreLink); err != nil {
				fmt.Fprintf(out, "⚠️ не удалось подготовить каталоги на USB: %v\n", err)
			} else if n > 0 {
				fmt.Fprintf(out, "▶ каталоги приложения заранее перенаправлены на USB (%s): %d\n", usbMount, n)
			}
			EnsureExec(ctx, usbMount, out)
		}
		step(ctx, out, "скрипт установки %s", a.InstallScript)
		if err := runInstallScript(ctx, root, a, out); err != nil {
			// z2k мог установиться и запуститься, а упасть уже после (например, на интерактивном меню).
			// Тогда установку не бросаем: дальше перенос на USB, хук и манифест.
			if a.ID == "z2k" && z2kInstalledAt(root) {
				fmt.Fprintf(out, "⚠️ скрипт установки z2k завершился с ошибкой (%v), но z2k установлен — продолжаю\n", err)
			} else {
				return fmt.Errorf("скрипт установки %s: %w", a.ID, err)
			}
		}
	case a.Pkg != "":
		if usbMount != "" && len(a.PreLink) > 0 {
			if n, err := PreLinkToUSB(root, usbMount, a.ID, a.PreLink); err != nil {
				fmt.Fprintf(out, "⚠️ не удалось подготовить каталоги на USB: %v\n", err)
			} else if n > 0 {
				fmt.Fprintf(out, "▶ каталоги данных заранее перенаправлены на USB (%s): %d\n", usbMount, n)
			}
		}
		pkgs := append([]string{a.Pkg}, a.AltPkgs...)
		var lastErr error
		installed := false
		for _, p := range pkgs {
			step(ctx, out, "opkg install %s", p)
			if err := opkgRAM(ctx, 5*time.Minute, out, "install", p); err == nil {
				installed = true
				break
			} else {
				lastErr = err
			}
		}
		if !installed {
			return fmt.Errorf("установка %s: %w", a.ID, lastErr)
		}
	default:
		return errors.New("у приложения не задан способ установки")
	}

	recordManifest(root, a, before, usbMount, false) // найти доп. пути до переноса на USB
	if usbMount != "" {
		step(ctx, out, "проверка размещения на USB")
		paths := AppPaths(root, a)
		stopped := false
		if NeedsMove(root, paths) {
			stopped = appServices(ctx, root, a, "stop", out)
		}
		moved, err := RelocateToUSB(root, usbMount, a.ID, paths)
		if stopped {
			appServices(ctx, root, a, "start", out)
		}
		if err != nil {
			return err
		}
		if moved > 0 || linked(root, paths) {
			EnsureExec(ctx, usbMount, out)
			fmt.Fprintf(out, "▶ перенесено на USB (%s): %d объектов, оставлены симлинки\n", usbMount, moved)
			if err := InstallMountHook(root, usbMount, a.InitNames); err != nil {
				fmt.Fprintf(out, "⚠️ хук ожидания USB не записан: %v\n", err)
			}
		}
	}
	if a.ID == "z2k" {
		// У z2k.sh нет флага «сразу с веб-панелью» (панель ставится отдельно, меню [P]) — ставим её сами.
		// Сбой панели не отменяет уже готовую установку z2k.
		step(ctx, out, "веб-панель z2k")
		if err := Z2KPanelInstall(ctx, root, out); err != nil {
			fmt.Fprintf(out, "⚠️ z2k установлен, но веб-панель не установлена: %v\nЕё можно поставить позже кнопкой в карточке z2k.\n", err)
		} else {
			fmt.Fprintln(out, "▶ веб-панель z2k установлена")
		}
	}
	return nil
}

// Update обновляет установленное приложение.
func Update(ctx context.Context, root string, a App, usbMount, repoArch string, out io.Writer) error {
	before := takeSnap(root, a)
	if a.InstallScript == "" {
		defer recordManifest(root, a, before, usbMount, false)
	}
	if a.InstallScript != "" {
		return Install(ctx, root, a, usbMount, repoArch, out)
	}
	fmt.Fprintln(out, "▶ opkg update")
	if err := RunOp(ctx, 3*time.Minute, out, "opkg", "update"); err != nil {
		return fmt.Errorf("opkg update: %w", err)
	}
	pkgs := append([]string{a.Pkg}, a.AltPkgs...)
	var lastErr error
	for _, p := range pkgs {
		if p == "" {
			continue
		}
		fmt.Fprintf(out, "▶ opkg upgrade %s\n", p)
		if err := opkgRAM(ctx, 5*time.Minute, out, "upgrade", p); err == nil {
			recordManifest(root, a, before, usbMount, false)
			if usbMount != "" {
				_, _ = RelocateToUSB(root, usbMount, a.ID, AppPaths(root, a))
			}
			return nil
		} else {
			lastErr = err
		}
	}
	return fmt.Errorf("обновление %s: %w", a.ID, lastErr)
}

// Uninstall останавливает службы приложения, удаляет пакет и перенесённые файлы на USB.
func Uninstall(ctx context.Context, root string, a App, usbMount string, out io.Writer) error {
	for _, name := range a.InitNames {
		matches, _ := filepath.Glob(filepath.Join(root, "opt/etc/init.d", "S*"+name+"*"))
		for _, s := range matches {
			fmt.Fprintf(out, "▶ останавливаю %s\n", filepath.Base(s))
			_ = RunOp(ctx, 20*time.Second, out, s, "stop")
		}
	}
	if a.Pkg != "" {
		for _, p := range append([]string{a.Pkg}, a.AltPkgs...) {
			if p == "" {
				continue
			}
			fmt.Fprintf(out, "▶ opkg remove %s\n", p)
			_ = RunOp(ctx, 2*time.Minute, out, "opkg", "remove", p)
		}
	}
	extra := map[string]bool{}
	if m, ok := LoadManifest(root, a.ID); ok {
		for _, e := range m.ExtraPaths {
			extra[e] = true
		}
	}
	for _, rel := range AppPaths(root, a) {
		p := filepath.Join(root, strings.TrimPrefix(rel, "/"))
		if st, err := os.Lstat(p); err == nil {
			if st.Mode()&os.ModeSymlink != 0 || a.InstallScript != "" || extra[rel] {
				_ = os.RemoveAll(p)
			}
		}
	}
	if usbMount != "" {
		_ = os.RemoveAll(filepath.Join(usbMount, "rtk-apps", a.ID))
	}
	RemoveLaterPkgs(ctx, root, a, out)
	if m, ok := LoadManifest(root, a.ID); ok {
		removeManifestItems(ctx, root, a, m, false, out)
	}
	_ = os.Remove(manifestPath(root, a.ID))
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// linked — есть ли среди путей приложения симлинки (приложение живёт на USB).
func linked(root string, rels []string) bool {
	for _, rel := range rels {
		if st, err := os.Lstat(filepath.Join(root, strings.TrimPrefix(rel, "/"))); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// EnsureExec снимает noexec с раздела USB (KeeneticOS монтирует USB с noexec), чтобы программы
// перенесённых приложений запускались. Подменяется в тестах.
var EnsureExec = func(ctx context.Context, usbMount string, out io.Writer) {
	real, err := filepath.EvalSymlinks(usbMount)
	if err != nil {
		return
	}
	if err := RunOp(ctx, 15*time.Second, out, "mount", "-o", "remount,exec", real); err != nil {
		fmt.Fprintf(out, "⚠️ не удалось снять noexec с %s: %v\n", real, err)
	}
}

// Installed — приложение есть на диске (по его путям). os.Stat идёт по симлинкам: ссылка на пропавший
// USB (флешку отформатировали, вынули, она умерла) установленным не считается.
func Installed(root string, a App) bool {
	for _, p := range a.Paths {
		if _, err := os.Stat(filepath.Join(root, p)); err == nil {
			return true
		}
	}
	return false
}

// ConflictInstalled — имя установленного приложения, с которым a конфликтует ("" — нет). Конфликт взаимный:
// учитывается и a.Conflicts, и Conflicts других приложений.
func ConflictInstalled(root string, a App) string {
	for _, b := range Catalog {
		if b.ID == a.ID {
			continue
		}
		if (slices.Contains(a.Conflicts, b.ID) || slices.Contains(b.Conflicts, a.ID)) && Installed(root, b) {
			return b.Name
		}
	}
	return ""
}

// Z2KPanelSetAuth включает/выключает вход в веб-панель z2k ровно как меню z2k ([P] → 6): set_flag
// Z2K_PANEL_AUTH 0|1 в opt/zapret2/config и сброс сессий. Своего пароля нет — панель спрашивает учётку
// веб-интерфейса роутера; auth.sh читает флаг на каждом запросе, перезапуск не нужен.
func Z2KPanelSetAuth(ctx context.Context, root string, on bool, out io.Writer) error {
	zd := filepath.Join(root, z2kDir)
	if err := z2kNeed(zd, "lib/utils.sh"); err != nil {
		return err
	}
	cfg := filepath.Join(zd, "config")
	v := "0"
	if on {
		v = "1"
	}
	sh := `set -e; ZAPRET2_DIR=` + shellQuote(zd) + `; export ZAPRET2_DIR
. ` + shellQuote(filepath.Join(zd, "lib/utils.sh")) + `
touch ` + shellQuote(cfg) + `
set_flag Z2K_PANEL_AUTH ` + v + ` ` + shellQuote(cfg) + `
rm -rf /tmp/z2k-panel-sessions`
	if err := RunOp(ctx, time.Minute, out, z2kShell(root), "-c", sh); err != nil {
		return err
	}
	if ReadZ2KPanel(root).Auth != on {
		return fmt.Errorf("флаг Z2K_PANEL_AUTH не изменился")
	}
	return nil
}

// dangling — p является симлинком, цель которого не существует.
func dangling(p string) bool {
	st, err := os.Lstat(p)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, err = os.Stat(p)
	return err != nil
}

func appLinkPaths(a App) []string {
	return append(append([]string{}, a.Paths...), a.PreLink...)
}

func appLinkPathsRoot(root string, a App) []string {
	return append(AppPaths(root, a), a.PreLink...)
}

// BrokenLinks — пути приложения (Paths и PreLink), которые стали ссылками в никуда: файлы были на USB,
// а раздела больше нет или он пуст.
func BrokenLinks(root string, a App) []string {
	var r []string
	seen := map[string]bool{}
	for _, rel := range appLinkPathsRoot(root, a) {
		p := filepath.Join(root, rel)
		if !seen[p] && dangling(p) {
			seen[p] = true
			r = append(r, p)
		}
	}
	return r
}

// BrokenUSB — от приложения остались только ссылки на пропавший USB.
func BrokenUSB(root string, a App) bool { return !Installed(root, a) && len(BrokenLinks(root, a)) > 0 }

func removeDangling(root string, a App) int {
	n := 0
	for _, p := range BrokenLinks(root, a) {
		if os.Remove(p) == nil {
			n++
		}
	}
	return n
}

// orphanInits — init-скрипты приложения в opt/etc/init.d (по InitNames; у z2k — его службы).
func orphanInits(root string, a App) []string {
	dir := filepath.Join(root, "opt/etc/init.d")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var r []string
	for _, e := range ents {
		n := e.Name()
		if len(n) < 4 || n[0] != 'S' {
			continue
		}
		base := strings.TrimLeft(n[1:], "0123456789")
		match := false
		for _, in := range a.InitNames {
			if base == in {
				match = true
			}
		}
		if a.ID == "z2k" && (base == "zapret2" || strings.HasPrefix(base, "z2k-") || base == "tg-tunnel") {
			match = true
		}
		if match {
			r = append(r, filepath.Join(dir, n))
		}
	}
	return r
}

// CleanBroken убирает хвосты приложения, чьи файлы пропали вместе с USB: ссылки в никуда, его init-скрипты
// (остановив службы) и запись opkg. Работает, только если приложение действительно сломано (BrokenUSB):
// у здорового приложения ничего не трогает.
func CleanBroken(ctx context.Context, root string, a App, out io.Writer) error {
	if Installed(root, a) || !HasLeftovers(root, a) {
		return fmt.Errorf("%s не выглядит сломанным — чистить нечего", a.Name)
	}
	for _, s := range orphanInits(root, a) {
		if protectedInit(filepath.Base(s)) {
			continue
		}
		step(ctx, out, "остановка и удаление %s", filepath.Base(s))
		_ = RunOp(ctx, 30*time.Second, out, s, "stop")
		os.Remove(s)
	}
	n := removeDangling(root, a)
	fmt.Fprintf(out, "▶ убрано ссылок на пропавший USB: %d\n", n)
	if a.Pkg != "" {
		st, _ := os.ReadFile(filepath.Join(root, "opt/lib/opkg/status"))
		for _, p := range append([]string{a.Pkg}, a.AltPkgs...) {
			if !protectedPkgs[p] && strings.Contains(string(st), "Package: "+p+"\n") {
				step(ctx, out, "opkg remove %s", p)
				_ = RunOp(ctx, 2*time.Minute, out, "opkg", "remove", "--force-depends", p)
			}
		}
	}
	if m, ok := LoadManifest(root, a.ID); ok {
		removeManifestItems(ctx, root, a, m, true, out)
	}
	_ = os.Remove(manifestPath(root, a.ID))
	return nil
}

// runInstallScript запускает скрипт установки приложения.
// z2k: скачать в /tmp и запустить «sh z2k.sh install» со stdin из /dev/null. Без аргументов z2k.sh после
// установки (или сразу, если z2k уже стоит) открывает интерактивное меню, которое читает /dev/tty и падает
// без терминала. Команда install при не-TTY после установки выходит без меню.
func runInstallScript(ctx context.Context, root string, a App, out io.Writer) error {
	if a.ID != "z2k" {
		return RunOp(ctx, 8*time.Minute, out, "/bin/sh", "-c", "curl -fsSL "+shellQuote(a.InstallScript)+" | sh")
	}
	f := filepath.Join(os.TempDir(), "z2k-install.sh")
	cmd := "rm -f " + shellQuote(f) + " && curl -fsSL " + shellQuote(a.InstallScript) + " -o " + shellQuote(f) +
		" && " + z2kShell(root) + " " + shellQuote(f) + " install </dev/null; rc=$?; rm -f " + shellQuote(f) + "; exit $rc"
	return RunOp(ctx, 8*time.Minute, out, z2kShell(root), "-c", cmd)
}

// z2kInstalledAt — z2k установлен (как проверяет сам z2k: есть исполняемый nfqws2).
func z2kInstalledAt(root string) bool {
	st, err := os.Stat(filepath.Join(root, "opt/zapret2/nfq2/nfqws2"))
	return err == nil && !st.IsDir()
}

// needsMove — хотя бы один путь существует и ещё не симлинк.
// NeedsMove — хотя бы один путь приложения лежит во встроенной памяти (не симлинк).
func NeedsMove(root string, rels []string) bool {
	for _, rel := range rels {
		if st, err := os.Lstat(filepath.Join(root, strings.TrimPrefix(rel, "/"))); err == nil && st.Mode()&os.ModeSymlink == 0 {
			return true
		}
	}
	return false
}

// z2kServices — stop/start служб z2k (обратный порядок при запуске). true — что-то запускали.
func appServices(ctx context.Context, root string, a App, action string, out io.Writer) bool {
	var scripts []string
	for _, name := range a.InitNames {
		m, _ := filepath.Glob(filepath.Join(root, "opt/etc/init.d", "S*"+name+"*"))
		scripts = append(scripts, m...)
	}
	seen := map[string]bool{}
	var list []string
	for _, s := range scripts {
		if !seen[s] {
			seen[s] = true
			list = append(list, s)
		}
	}
	sort.Strings(list)
	if action == "start" {
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
	}
	for _, s := range list {
		fmt.Fprintf(out, "▶ %s %s\n", action, filepath.Base(s))
		_ = RunOp(ctx, 30*time.Second, out, s, action)
	}
	return len(list) > 0
}

// MoveToUSB переносит уже установленное приложение на USB (со службами, остановленными на время переноса).
func MoveToUSB(ctx context.Context, root string, a App, usbMount string, out io.Writer) error {
	before := takeSnap(root, a)
	defer recordManifest(root, a, before, usbMount, false)
	paths := AppPaths(root, a)
	stopped := false
	if NeedsMove(root, paths) {
		stopped = appServices(ctx, root, a, "stop", out)
	}
	moved, err := RelocateToUSB(root, usbMount, a.ID, paths)
	if stopped {
		appServices(ctx, root, a, "start", out)
	}
	if err != nil {
		return err
	}
	if moved > 0 || linked(root, paths) {
		EnsureExec(ctx, usbMount, out)
		if err := InstallMountHook(root, usbMount, a.InitNames); err != nil {
			fmt.Fprintf(out, "⚠️ хук ожидания USB не записан: %v\n", err)
		}
	}
	fmt.Fprintf(out, "▶ перенесено на USB (%s): %d объектов, оставлены симлинки\n", usbMount, moved)
	return nil
}
