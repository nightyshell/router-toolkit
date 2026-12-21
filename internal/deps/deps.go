// Package deps: «нужная программа не найдена — поставить пакет Entware самим».
// Модули перечисляют нужные им программы (parted, mkfs.ext4, ssh …), Ensure сопоставляет их пакетам opkg,
// проверяет место на /opt, обновляет списки, ставит и проверяет, что программы появились.
// Вызывать нужно ПОСЛЕ того, как пользователь подтвердил само действие (форматирование, открытие доступа…),
// но ДО его первого шага — иначе установка может застать диск уже отмонтированным.
package deps

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// BinPkg — какой пакет Entware даёт программу. Имена сверены со списками Packages на bin.entware.net
// для aarch64-k3.10 и mipselsf-k3.4 (одинаковы в обеих архитектурах).
var BinPkg = map[string]string{
	"parted": "parted",
	// util-linux в Entware разбит на пакеты по программам
	"blockdev": "blockdev", "wipefs": "wipefs", "sfdisk": "sfdisk",
	"mkswap": "swap-utils", "swapon": "swap-utils", "swapoff": "swap-utils", "swaplabel": "swap-utils",
	"mount": "mount-utils", "umount": "mount-utils", "findmnt": "mount-utils",
	"mkfs.exfat": "exfat-mkfs", "mkntfs": "ntfs-3g-utils", "mkfs.ntfs": "ntfs-3g-utils", "fsck.exfat": "exfat-fsck",
	"fuser":     "psmisc",
	"mkfs.ext4": "e2fsprogs", "mkfs.ext3": "e2fsprogs", "mke2fs": "e2fsprogs",
	"e2fsck": "e2fsprogs",
	// в Entware tune2fs, resize2fs и dumpe2fs — отдельные пакеты (проверено: opkg find на роутере)
	"tune2fs": "tune2fs", "resize2fs": "resize2fs", "dumpe2fs": "dumpe2fs",
	"blkid": "blkid", "lsblk": "lsblk", "fdisk": "fdisk",
	"smartctl": "smartmontools", "hdparm": "hdparm",
	"ssh": "openssh-client", "dbclient": "dropbear", "cloudflared": "cloudflared",
	"curl": "curl", "jq": "jq", "socat": "socat",
}

// Need — одна потребность: программа Bin (или собственная проверка OK) и пакет Pkg, который её даёт.
type Need struct {
	Name string      // как показать пользователю
	Pkg  string      // пакет opkg
	OK   func() bool // уже есть?
}

// Bin — потребность «программа bin есть в PATH». Пакет берётся из BinPkg.
func Bin(bin string) (Need, bool) {
	pk, ok := BinPkg[bin]
	if !ok {
		return Need{}, false
	}
	return Need{Name: bin, Pkg: pk, OK: func() bool { _, err := lookPath(bin); return err == nil }}, true
}

// Runner — то, что нужно Ensure от системы (подменяется в тестах).
type Runner interface {
	Opkg(ctx context.Context, out io.Writer, args ...string) (string, error)
	FreeKB(path string) (uint64, error)
}

type sysRunner struct{}

func (sysRunner) Opkg(ctx context.Context, out io.Writer, args ...string) (string, error) {
	var b bytes.Buffer
	w := io.Writer(&b)
	if out != nil {
		w = io.MultiWriter(&b, out)
	}
	cmd := exec.CommandContext(ctx, "opkg", args...)
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	return b.String(), err
}

func (sysRunner) FreeKB(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize) / 1024, nil
}

var (
	lookPath        = exec.LookPath
	run      Runner = sysRunner{}
	optPath         = "/opt"
)

// Missing — пакеты, которых не хватает (без повторов, по порядку).
func Missing(needs ...Need) []string {
	var pk []string
	seen := map[string]bool{}
	for _, n := range needs {
		if n.OK != nil && n.OK() {
			continue
		}
		if !seen[n.Pkg] {
			seen[n.Pkg] = true
			pk = append(pk, n.Pkg)
		}
	}
	return pk
}

// ForBins собирает потребности для списка программ; неизвестные программы возвращаются отдельно.
func ForBins(bins ...string) (needs []Need, unknown []string) {
	seen := map[string]bool{}
	for _, b := range bins {
		if seen[b] {
			continue
		}
		seen[b] = true
		if n, ok := Bin(b); ok {
			needs = append(needs, n)
		} else if _, err := lookPath(b); err != nil {
			unknown = append(unknown, b)
		}
	}
	return
}

// baseLibs — всегда есть в Entware, в зависимости не разворачиваем.
var baseLibs = map[string]bool{"libc": true, "libssp": true, "librt": true, "libpthread": true, "libgcc": true, "terminfo": false}

// pkgInfo — разбор вывода `opkg info <пакет>` (у Entware нет Installed-Size, есть Size — размер .ipk).
type pkgInfo struct {
	Name      string
	Size      uint64
	Depends   []string
	Installed bool
	Found     bool
}

var (
	sizeRe = regexp.MustCompile(`(?m)^Size:\s*(\d+)`)
	depsRe = regexp.MustCompile(`(?m)^Depends:\s*(.+)$`)
	statRe = regexp.MustCompile(`(?m)^Status:.*\binstalled\b`)
)

func parseInfo(name, out string) pkgInfo {
	pi := pkgInfo{Name: name, Found: strings.Contains(out, "Package: "+name+"\n")}
	if m := sizeRe.FindStringSubmatch(out); m != nil {
		pi.Size, _ = strconv.ParseUint(m[1], 10, 64)
	}
	if m := depsRe.FindStringSubmatch(out); m != nil {
		for _, d := range strings.Split(m[1], ",") {
			d = strings.TrimSpace(d)
			if i := strings.IndexAny(d, " ("); i > 0 {
				d = d[:i]
			}
			if d != "" && !baseLibs[d] {
				pi.Depends = append(pi.Depends, d)
			}
		}
	}
	pi.Installed = statRe.MatchString(out) && !strings.Contains(out, "not-installed")
	return pi
}

// plan: пакеты и их ещё не установленные зависимости (глубина до 3), с суммарным размером скачивания.
func plan(ctx context.Context, pkgs []string) (all []pkgInfo, dl uint64, err error) {
	seen := map[string]bool{}
	var walk func(name string, depth int) error
	walk = func(name string, depth int) error {
		if seen[name] || depth > 3 {
			return nil
		}
		seen[name] = true
		out, _ := run.Opkg(ctx, nil, "info", name)
		pi := parseInfo(name, out)
		if !pi.Found {
			if depth == 0 {
				return fmt.Errorf("пакета %s нет в подключённых репозиториях Entware", name)
			}
			return nil // зависимость, которую opkg разрешит сам (виртуальный пакет)
		}
		if pi.Installed {
			return nil
		}
		all = append(all, pi)
		dl += pi.Size
		for _, d := range pi.Depends {
			if err := walk(d, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, p := range pkgs {
		if err := walk(p, 0); err != nil {
			return nil, 0, err
		}
	}
	return all, dl, nil
}

// instFactor: .ipk сжат; распакованные бинарники и библиотеки занимают примерно в 3 раза больше.
const instFactor = 3

// reserveKB — запас на метаданные opkg и округление блоков UBIFS.
const reserveKB = 1024

// Ensure ставит недостающие пакеты и проверяет результат. out получает короткие сообщения для пользователя.
// Ошибка — понятная фраза: что поставить вручную или почему не хватило места.
func Ensure(ctx context.Context, out io.Writer, needs ...Need) error {
	pkgs := Missing(needs...)
	if len(pkgs) == 0 {
		return nil
	}
	fmt.Fprintf(out, "📦 Нужны пакеты: %s. Проверяю место и ставлю…\n", strings.Join(pkgs, ", "))
	if _, err := run.Opkg(ctx, nil, "update"); err != nil {
		return fmt.Errorf("не удалось обновить списки пакетов (нет интернета на роутере?): %v. Поставьте вручную: opkg install %s", err, strings.Join(pkgs, " "))
	}
	all, dl, err := plan(ctx, pkgs)
	if err != nil {
		return err
	}
	var extra []string
	for _, pi := range all {
		isTop := false
		for _, p := range pkgs {
			if p == pi.Name {
				isTop = true
			}
		}
		if !isTop {
			extra = append(extra, pi.Name)
		}
	}
	need := (dl*instFactor+1023)/1024 + reserveKB
	free, ferr := run.FreeKB(optPath)
	fmt.Fprintf(out, "   скачать ≈ %d КБ, займёт ≈ %d КБ, свободно на /opt: %d КБ", (dl+1023)/1024, (dl*instFactor+1023)/1024, free)
	if len(extra) > 0 {
		fmt.Fprintf(out, "\n   вместе с зависимостями: %s", strings.Join(extra, ", "))
	}
	fmt.Fprintln(out)
	if ferr == nil && free < need {
		return fmt.Errorf("на /opt мало места: нужно около %d КБ, свободно %d КБ. Освободите место (удалите ненужные пакеты) или перенесите Entware на USB-накопитель", need, free)
	}
	if _, err := run.Opkg(ctx, nil, append([]string{"install"}, pkgs...)...); err != nil {
		return fmt.Errorf("установка %s не удалась: %v", strings.Join(pkgs, ", "), err)
	}
	var still []string
	for _, n := range needs {
		if n.OK != nil && !n.OK() {
			still = append(still, n.Name)
		}
	}
	if len(still) > 0 {
		sort.Strings(still)
		return fmt.Errorf("пакеты установлены, но программ по-прежнему нет в PATH: %s", strings.Join(still, ", "))
	}
	fmt.Fprintf(out, "✅ Пакеты установлены: %s\n", strings.Join(pkgs, ", "))
	return nil
}

// EnsureBins — Ensure для списка имён программ. Неизвестные (не из BinPkg и не найденные) дают ошибку.
func EnsureBins(ctx context.Context, out io.Writer, bins ...string) error {
	needs, unknown := ForBins(bins...)
	if len(unknown) > 0 {
		return fmt.Errorf("нет программы %s, и я не знаю, каким пакетом её поставить", strings.Join(unknown, ", "))
	}
	return Ensure(ctx, out, needs...)
}
