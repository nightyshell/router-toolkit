package storage

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// Отчёт о месте: где стоит Entware (/opt), сколько свободно, сколько занимают сам rtk, пакеты, от которых
// он зависит, и сторонние приложения Entware (z2k, nfqws2, awg-manager, MagiTrickle, firc, sing-box).
// Только чтение: ничего не устанавливается и не меняется.

// FSUsage — место на файловой системе.
type FSUsage struct {
	Dev, Dir, FS       string
	Total, Avail, Used uint64
}

// OptUsage — место на разделе, где установлен Entware (/opt). ok=false, если /opt не найден.
func OptUsage(mounts []Mount) (FSUsage, bool) {
	for _, m := range mounts {
		if m.Dir == "/opt" {
			return FSUsage{Dev: m.Dev, Dir: m.Dir, FS: m.FS, Total: m.Total, Avail: m.Avail, Used: m.Total - m.Free}, true
		}
	}
	return FSUsage{}, false
}

// DirSize — суммарный размер файлов каталога (или одного файла); симлинки не разыменовываются.
// Файлы на других файловых системах (например, перенесённые на USB) тоже учитываются, если доступны по симлинку-каталогу.
func DirSize(path string) uint64 {
	var total uint64
	seen := map[string]bool{}
	var walk func(p string, depth int)
	walk = func(p string, depth int) {
		st, err := os.Lstat(p)
		if err != nil {
			return
		}
		if st.Mode()&os.ModeSymlink != 0 {
			if depth > 0 {
				return
			}
			t, err := filepath.EvalSymlinks(p)
			if err != nil {
				return
			}
			walk(t, depth+1)
			return
		}
		if !st.IsDir() {
			total += uint64(st.Size())
			return
		}
		filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			if sys, ok := info.Sys().(*syscall.Stat_t); ok && sys.Nlink > 1 {
				k := fmt.Sprintf("%d:%d", sys.Dev, sys.Ino)
				if seen[k] {
					return nil
				}
				seen[k] = true
			}
			total += uint64(info.Size())
			return nil
		})
	}
	walk(path, 0)
	return total
}

// OpkgPkg — установленный пакет из /opt/lib/opkg/status.
type OpkgPkg struct {
	Name          string
	Version       string
	InstalledSize uint64
	Files         []string
}

// ParseStatus разбирает формат /opt/lib/opkg/status (записи через пустую строку, как в control).
func ParseStatus(b []byte) []OpkgPkg {
	var out []OpkgPkg
	for _, block := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n\n") {
		var p OpkgPkg
		installed := false
		for _, l := range strings.Split(block, "\n") {
			k, v, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			switch k {
			case "Package":
				p.Name = v
			case "Version":
				p.Version = v
			case "Installed-Size":
				n, _ := strconv.ParseUint(v, 10, 64)
				p.InstalledSize = n
			case "Status":
				installed = strings.Contains(v, " installed")
			}
		}
		if p.Name != "" && installed {
			out = append(out, p)
		}
	}
	return out
}

// AppSpec — стороннее приложение: имена пакетов opkg, каталоги/файлы, которые оно занимает, и скрипты init.d.
type AppSpec struct {
	ID, Name string
	Pkgs     []string // точные имена или префиксы с *
	Paths    []string // относительно корня (обычно /)
	Init     []string // имена скриптов в /opt/etc/init.d (без префикса Sxx/Kxx), для ожидания USB
}

// ExtraApps — приложения, которые владелец назвал «дополнительными утилитами».
// Пути взяты из README проектов (z2k: /opt/zapret2, /opt/etc/zapret2; nfqws2-keenetic: /opt/usr/bin/nfqws2,
// /opt/etc/nfqws2, /opt/usr/share/nfqws2). Остальные — по соглашениям Entware; если путь другой,
// размер берётся из списка файлов пакета opkg.
var ExtraApps = []AppSpec{
	{ID: "z2k", Name: "z2k", Pkgs: []string{"z2k", "zapret2*"}, Paths: []string{"opt/zapret2", "opt/etc/zapret2"}, Init: []string{"zapret2", "z2k"}},
	{ID: "nfqws2", Name: "nfqws2", Pkgs: []string{"nfqws2*"}, Paths: []string{"opt/usr/bin/nfqws2", "opt/etc/nfqws2", "opt/usr/share/nfqws2"}, Init: []string{"nfqws2", "nfqws2-keenetic"}},
	{ID: "awg-manager", Name: "AWG Manager", Pkgs: []string{"awg-manager"}, Paths: []string{"opt/bin/awg-manager", "opt/etc/awg-manager", "opt/share/awg-manager"}, Init: []string{"awg-manager"}},
	{ID: "magitrickle", Name: "MagiTrickle", Pkgs: []string{"magitrickle*"}, Paths: []string{"opt/bin/magitrickle", "opt/etc/magitrickle"}, Init: []string{"magitrickle"}},
	{ID: "firc", Name: "firc", Pkgs: []string{"firc*"}, Paths: []string{"opt/bin/firc", "opt/etc/firc", "opt/share/firc"}, Init: []string{"firc"}},
	{ID: "sing-box", Name: "sing-box", Pkgs: []string{"sing-box", "sing-box-*"}, Paths: []string{"opt/bin/sing-box", "opt/usr/bin/sing-box", "opt/etc/sing-box"}, Init: []string{"sing-box"}},
}

func matchPkg(name string, pats []string) bool {
	for _, p := range pats {
		if strings.HasSuffix(p, "*") {
			if strings.HasPrefix(name, strings.TrimSuffix(p, "*")) {
				return true
			}
		} else if name == p {
			return true
		}
	}
	return false
}

// AppSize — размер приложения.
type AppSize struct {
	Spec      AppSpec
	Installed bool
	Pkgs      []string // установленные пакеты opkg
	Size      uint64   // байт на диске (по файлам; если файлы не найдены — Installed-Size)
	FromOpkg  bool
	OnUSB     bool // часть файлов лежит вне раздела /opt (перенесена на USB)
	Broken    bool // часть путей — ссылки на пропавший USB
}

// opkgFiles читает список файлов пакета (/opt/lib/opkg/info/<pkg>.list).
func opkgFiles(root, name string) []string {
	b, err := os.ReadFile(filepath.Join(root, "opt/lib/opkg/info", name+".list"))
	if err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func devOf(path string) uint64 {
	var st syscall.Stat_t
	if syscall.Stat(path, &st) != nil {
		return 0
	}
	return uint64(st.Dev)
}

// AppSizes — установленные и неустановленные сторонние приложения с размерами. root — корень (обычно "/").
func AppSizes(root string, pkgs []OpkgPkg) []AppSize {
	optDev := devOf(filepath.Join(root, "opt"))
	var out []AppSize
	for _, spec := range ExtraApps {
		a := AppSize{Spec: spec}
		files := map[string]bool{}
		var opkgSum uint64
		for _, p := range pkgs {
			if matchPkg(p.Name, spec.Pkgs) {
				a.Pkgs = append(a.Pkgs, p.Name)
				opkgSum += p.InstalledSize
				for _, f := range opkgFiles(root, p.Name) {
					files[f] = true
				}
			}
		}
		for _, p := range spec.Paths {
			full := filepath.Join(root, p)
			if _, err := os.Lstat(full); err == nil {
				files[full] = true
			}
		}
		// вложенные пути не считаем дважды
		var list []string
		for f := range files {
			list = append(list, filepath.Clean(f))
		}
		sort.Strings(list)
		var kept []string
		for _, f := range list {
			nested := false
			for _, k := range kept {
				if strings.HasPrefix(f, k+"/") {
					nested = true
					break
				}
			}
			if !nested {
				kept = append(kept, f)
			}
		}
		for _, f := range kept {
			st, err := os.Lstat(f)
			if err != nil {
				continue
			}
			if st.Mode()&os.ModeSymlink != 0 {
				if _, err := os.Stat(f); err != nil { // ссылка на пропавший USB — файлов нет
					a.Broken = true
					continue
				}
			}
			a.Size += DirSize(f)
			target := f
			if st.Mode()&os.ModeSymlink != 0 {
				if t, err := filepath.EvalSymlinks(f); err == nil {
					target = t
				}
			}
			if d := devOf(target); d != 0 && optDev != 0 && d != optDev {
				a.OnUSB = true
			}
		}
		a.Installed = a.Size > 0 || (len(a.Pkgs) > 0 && !a.Broken)
		if a.Size == 0 && opkgSum > 0 {
			a.Size, a.FromOpkg = opkgSum, true
		}
		out = append(out, a)
	}
	return out
}

// PkgSize — размер пакета rtk-зависимостей.
type PkgSize struct {
	Name string
	Size uint64
}

// RuntimePkgs — пакеты Entware, которые нужны rtk и его модулям (учёт места на /opt): curl и его библиотеки,
// OpenSSH-клиент для туннелей, утилиты разметки и форматирования.
var RuntimePkgs = []string{"curl", "libcurl", "libopenssl", "libnghttp2", "zlib", "ca-bundle", "ca-certificates",
	"openssh-client", "cloudflared", "parted", "e2fsprogs", "tune2fs", "blkid", "lsblk", "blockdev", "swap-utils",
	"exfat-mkfs", "libblkid", "libuuid"}

// RuntimeFiles — файлы, которые rtk скачивает сам, не через opkg (клиент CloudPub clo).
var RuntimeFiles = []string{"opt/share/rtk/clo"}

// underRoot — путь из списка файлов opkg (/opt/bin/x) внутри корня root (уже внутри — как есть).
func underRoot(root, f string) string {
	if root == "" || root == "/" || strings.HasPrefix(f, filepath.Clean(root)+"/") {
		return f
	}
	return filepath.Join(root, f)
}

// RuntimeSizes — RuntimePkgs (установленные) плюс RuntimeFiles (существующие) в одном списке.
func RuntimeSizes(root string, pkgs []OpkgPkg) []PkgSize {
	out := DependencySizes(root, pkgs, RuntimePkgs)
	for _, f := range RuntimeFiles {
		if st, err := os.Stat(filepath.Join(root, f)); err == nil && st.Mode().IsRegular() {
			out = append(out, PkgSize{filepath.Base(f), uint64(st.Size())})
		}
	}
	return out
}

// DependencySizes — какие из пакетов names установлены и сколько занимают (по файлам пакета, иначе Installed-Size).
func DependencySizes(root string, pkgs []OpkgPkg, names []string) []PkgSize {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var out []PkgSize
	for _, p := range pkgs {
		if !want[p.Name] {
			continue
		}
		var s uint64
		for _, f := range opkgFiles(root, p.Name) {
			if st, err := os.Lstat(underRoot(root, f)); err == nil && st.Mode().IsRegular() {
				s += uint64(st.Size())
			}
		}
		if s == 0 {
			s = p.InstalledSize
		}
		out = append(out, PkgSize{p.Name, s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// USBInfo — порты и накопители USB.
type USBInfo struct {
	Controllers int      // корневые концентраторы USB (usbN в sysfs) — признак, что порты есть
	Ports       int      // порты корневых концентраторов
	Devices     []string // подключённые USB-устройства: "1-1 090c:1000"
	Disks       []Disk
}

// USB — сведения о USB из sysfs. Порты без устройств KeeneticOS через show usb не показывает,
// поэтому наличие порта определяем по корневым концентраторам /sys/bus/usb/devices/usbN.
func USB() USBInfo {
	var u USBInfo
	roots, _ := filepath.Glob("/sys/bus/usb/devices/usb*")
	for _, r := range roots {
		base := filepath.Base(r)
		if strings.Contains(base, "-") {
			continue
		}
		u.Controllers++
		if b, err := os.ReadFile(filepath.Join(r, "maxchild")); err == nil {
			n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			u.Ports += n
		}
	}
	devs, _ := filepath.Glob("/sys/bus/usb/devices/*")
	for _, d := range devs {
		base := filepath.Base(d)
		if strings.HasPrefix(base, "usb") || strings.Contains(base, ":") || !strings.Contains(base, "-") {
			continue
		}
		v, _ := os.ReadFile(filepath.Join(d, "idVendor"))
		p, _ := os.ReadFile(filepath.Join(d, "idProduct"))
		u.Devices = append(u.Devices, strings.TrimSpace(base+" "+strings.TrimSpace(string(v))+":"+strings.TrimSpace(string(p))))
	}
	sort.Strings(u.Devices)
	u.Disks = Disks()
	return u
}

// LowSpace — порог предупреждения о малом месте на /opt: меньше 10 % или меньше 8 МиБ.
func LowSpace(u FSUsage) bool {
	if u.Total == 0 {
		return false
	}
	return u.Avail < 8<<20 || u.Avail*10 < u.Total
}
