// Package apps: каталог сторонних приложений Entware в один клик
// (z2k, nfqws2, awg-manager, firc, magitrickle, sing-box).
//
// Перед установкой проверяет свободное место и объём RAM, при нехватке места на /opt (или для тяжёлых
// пакетов) переносит файлы приложения на USB-раздел (роль «util», метка RTKUTIL) с симлинками в /opt
// и ставит хук ожидания монтирования USB при загрузке роутера (S05rtk-wait-usb + fs.d).
package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		Paths:          []string{"opt/zapret2", "opt/etc/zapret2"},
		InitNames:      []string{"zapret2", "z2k"},
		Unverified:     "интерактивность z2k.sh при запуске без терминала и список файлов для переноса на USB",
	},
	{
		ID:             "nfqws2",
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
	OK           bool
	UseUSB       bool     // рекомендуем/вынуждены переносить на USB
	Errors       []string // блокирующие причины
	Warnings     []string // предупреждения (установка возможна)
	NeedBytes    uint64
	TargetAvail  uint64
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
			r.Warnings = append(r.Warnings, "на /opt мало места — приложение будет перенесено на USB с симлинками")
		}
		return r
	}
	if optAvail >= need {
		r.TargetAvail = optAvail
		if a.Heavy && usbAvail == 0 {
			r.Warnings = append(r.Warnings, "тяжёлое приложение ставится во внутреннюю память /opt (USB-раздел не найден)")
		}
		return r
	}
	r.OK = false
	r.TargetAvail = optAvail
	if usbAvail > 0 {
		r.Errors = append(r.Errors, fmt.Sprintf("мало места: нужно ~%d МБ, свободно на /opt %d МБ, на USB %d МБ",
			need>>20, optAvail>>20, usbAvail>>20))
	} else {
		r.Errors = append(r.Errors, fmt.Sprintf("мало места на /opt: нужно ~%d МБ, свободно %d МБ (подключите USB-накопитель)",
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
		if err := copyPath(src, dst); err != nil {
			return moved, fmt.Errorf("перенос %s → %s: %w", src, dst, err)
		}
		if err := os.RemoveAll(src); err != nil {
			return moved, fmt.Errorf("удаление оригинала %s: %w", src, err)
		}
		if err := os.Symlink(dst, src); err != nil {
			return moved, fmt.Errorf("симлинк %s → %s: %w", src, dst, err)
		}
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
      [ -d "$MNT/rtk-apps" ] && exit 0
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
for name in %s; do
  for s in /opt/etc/init.d/S*"$name"*; do
    [ -x "$s" ] && "$s" start >/dev/null 2>&1 || true
  done
done
exit 0
`, usbMount, names)
	return os.WriteFile(filepath.Join(fsDir, "050-rtk-usb-apps.sh"), []byte(fsHook), 0o755)
}

// RunOp — запуск команды с жёстким таймаутом (подменяется в тестах).
var RunOp = func(ctx context.Context, timeout time.Duration, out io.Writer, name string, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// Install устанавливает приложение a; если usbMount != "" — переносит файлы на USB и ставит хук загрузки.
func Install(ctx context.Context, root string, a App, usbMount, repoArch string, out io.Writer) error {
	if _, err := EnsureRepo(root, a, repoArch); err != nil {
		return fmt.Errorf("репозиторий: %w", err)
	}
	if a.RepoScript != "" {
		fmt.Fprintf(out, "▶ добавляю репозиторий %s\n", a.RepoScript)
		if err := RunOp(ctx, 2*time.Minute, out, "/bin/sh", "-c", "wget -qO- "+shellQuote(a.RepoScript)+" | sh"); err != nil {
			return fmt.Errorf("добавление репозитория: %w", err)
		}
	}
	fmt.Fprintln(out, "▶ opkg update")
	if err := RunOp(ctx, 3*time.Minute, out, "opkg", "update"); err != nil {
		return fmt.Errorf("opkg update: %w", err)
	}
	if len(a.Deps) > 0 {
		fmt.Fprintf(out, "▶ зависимости: %s\n", strings.Join(a.Deps, " "))
		if err := RunOp(ctx, 5*time.Minute, out, "opkg", append([]string{"install"}, a.Deps...)...); err != nil {
			return fmt.Errorf("установка зависимостей: %w", err)
		}
	}
	switch {
	case a.InstallScript != "":
		fmt.Fprintf(out, "▶ скрипт установки %s\n", a.InstallScript)
		if err := RunOp(ctx, 8*time.Minute, out, "/bin/sh", "-c", "curl -fsSL "+shellQuote(a.InstallScript)+" | sh"); err != nil {
			return fmt.Errorf("скрипт установки %s: %w", a.ID, err)
		}
	case a.Pkg != "":
		pkgs := append([]string{a.Pkg}, a.AltPkgs...)
		var lastErr error
		installed := false
		for _, p := range pkgs {
			fmt.Fprintf(out, "▶ opkg install %s\n", p)
			if err := RunOp(ctx, 5*time.Minute, out, "opkg", "install", p); err == nil {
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

	if usbMount != "" {
		moved, err := RelocateToUSB(root, usbMount, a.ID, a.Paths)
		if err != nil {
			return err
		}
		if moved > 0 {
			fmt.Fprintf(out, "▶ перенесено на USB (%s): %d объектов, оставлены симлинки\n", usbMount, moved)
			if err := InstallMountHook(root, usbMount, a.InitNames); err != nil {
				fmt.Fprintf(out, "⚠️ хук ожидания USB не записан: %v\n", err)
			}
		}
	}
	return nil
}

// Update обновляет установленное приложение.
func Update(ctx context.Context, root string, a App, usbMount, repoArch string, out io.Writer) error {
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
		if err := RunOp(ctx, 5*time.Minute, out, "opkg", "upgrade", p); err == nil {
			if usbMount != "" {
				_, _ = RelocateToUSB(root, usbMount, a.ID, a.Paths)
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
	for _, rel := range a.Paths {
		p := filepath.Join(root, strings.TrimPrefix(rel, "/"))
		if st, err := os.Lstat(p); err == nil {
			if st.Mode()&os.ModeSymlink != 0 || a.InstallScript != "" {
				_ = os.RemoveAll(p)
			}
		}
	}
	if usbMount != "" {
		_ = os.RemoveAll(filepath.Join(usbMount, "rtk-apps", a.ID))
	}
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
