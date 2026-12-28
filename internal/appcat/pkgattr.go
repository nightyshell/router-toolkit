package appcat

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Пакеты, которые приложение каталога ставит само уже после своей установки (например, AWG Manager
// ставит ttyd через обычный opkg). Такие пакеты ложатся во встроенную память. Здесь они опознаются
// по тому, кто запустил opkg, и переносятся на USB к приложению.

// ProcRoot — корень /proc (подменяется в тестах).
var ProcRoot = "/proc"

type procEntry struct {
	pid, ppid int
	exe       string
	args      []string
}

func readProc(pid int) (procEntry, bool) {
	d := filepath.Join(ProcRoot, strconv.Itoa(pid))
	b, err := os.ReadFile(filepath.Join(d, "status"))
	if err != nil {
		return procEntry{}, false
	}
	e := procEntry{pid: pid}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "PPid:") {
			e.ppid, _ = strconv.Atoi(strings.TrimSpace(l[5:]))
		}
	}
	e.exe, _ = os.Readlink(filepath.Join(d, "exe"))
	e.exe = strings.TrimSuffix(e.exe, " (deleted)")
	if c, err := os.ReadFile(filepath.Join(d, "cmdline")); err == nil {
		for _, a := range strings.Split(string(c), "\x00") {
			if a != "" {
				e.args = append(e.args, a)
			}
		}
	}
	return e, true
}

func allProcs() []procEntry {
	ents, _ := os.ReadDir(ProcRoot)
	var r []procEntry
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := readProc(pid); ok {
			r = append(r, p)
		}
	}
	return r
}

func baseName(s string) string {
	s = strings.TrimSuffix(s, " (deleted)")
	return filepath.Base(s)
}

func isOpkg(p procEntry) bool {
	if baseName(p.exe) == "opkg" {
		return true
	}
	return len(p.args) > 0 && baseName(p.args[0]) == "opkg"
}

// appOfProc — какому приложению каталога принадлежит процесс ("" — никакому).
// Признак: исполняемый файл лежит в rtk-apps/<id>/ или называется как приложение,
// либо это shell-скрипт, в тексте которого упоминается приложение (так AWG Manager обновляет сам себя).
func appOfProc(p procEntry) string {
	exe := p.exe
	if i := strings.Index(exe, "/rtk-apps/"); i >= 0 {
		id := exe[i+len("/rtk-apps/"):]
		if j := strings.Index(id, "/"); j >= 0 {
			id = id[:j]
		}
		if _, ok := Find(id); ok {
			return id
		}
	}
	names := []string{baseName(exe)}
	if len(p.args) > 0 {
		names = append(names, baseName(p.args[0]))
	}
	for _, n := range names {
		for _, a := range Catalog {
			if n == a.ID || (a.Pkg != "" && n == a.Pkg) {
				return a.ID
			}
			for _, alt := range a.AltPkgs {
				if n == alt {
					return a.ID
				}
			}
		}
		if strings.HasPrefix(n, "awgm-") || n == "awg" {
			return "awg-manager"
		}
		if strings.HasPrefix(n, "z2k-") || n == "zapret2" {
			return "z2k"
		}
	}
	// shell со скриптом
	shell := false
	for _, n := range names {
		if n == "sh" || n == "ash" || n == "bash" {
			shell = true
		}
	}
	if shell {
		text := strings.Join(p.args, " ")
		for _, a := range Catalog {
			if strings.Contains(text, a.ID) || (a.Pkg != "" && strings.Contains(text, a.Pkg)) {
				return a.ID
			}
		}
	}
	return ""
}

func isRTK(p procEntry) bool {
	n := baseName(p.exe)
	return n == "rtk" || strings.HasPrefix(n, "rtk.")
}

// chainApp — приложение, запустившее процесс pid (по цепочке родителей). "" — не найдено или неоднозначно.
// Если в цепочке встретился сам rtk, установка сделана rtk (или человеком через бота) — не приписываем.
func chainApp(pid int) string {
	found := ""
	for depth := 0; depth < 16 && pid > 1; depth++ {
		p, ok := readProc(pid)
		if !ok {
			return ""
		}
		if isRTK(p) {
			return ""
		}
		if id := appOfProc(p); id != "" {
			if found != "" && found != id {
				return ""
			}
			found = id
		}
		if p.ppid == pid {
			break
		}
		pid = p.ppid
	}
	return found
}

// RunningOpkgApps — приложения, чьи процессы opkg работают прямо сейчас.
func RunningOpkgApps() map[string]bool {
	r := map[string]bool{}
	for _, p := range allProcs() {
		if isOpkg(p) {
			if id := chainApp(p.pid); id != "" {
				r[id] = true
			}
		}
	}
	return r
}

// pkgStatus — установленные пакеты: имя → зависимости.
type pkgStatus map[string][]string

func readStatus(root string) pkgStatus {
	st := pkgStatus{}
	b, _ := os.ReadFile(filepath.Join(root, "opt/lib/opkg/status"))
	cur := ""
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(l, "Package: "):
			cur = strings.TrimSpace(l[9:])
			if _, ok := st[cur]; !ok {
				st[cur] = nil
			}
		case strings.HasPrefix(l, "Depends: ") && cur != "":
			for _, d := range strings.Split(l[9:], ",") {
				d = strings.TrimSpace(d)
				if i := strings.IndexAny(d, " ("); i >= 0 {
					d = d[:i]
				}
				if d != "" {
					st[cur] = append(st[cur], d)
				}
			}
		case strings.TrimSpace(l) == "":
			cur = ""
		}
	}
	return st
}

// reverseUsers — установленные пакеты, которые зависят от pkg.
func (st pkgStatus) reverseUsers(pkg string) []string {
	var r []string
	for p, deps := range st {
		for _, d := range deps {
			if d == pkg {
				r = append(r, p)
				break
			}
		}
	}
	sort.Strings(r)
	return r
}

func appOwnPkgs(a App) map[string]bool {
	m := map[string]bool{}
	for _, p := range append([]string{a.Pkg}, a.AltPkgs...) {
		if p != "" {
			m[p] = true
		}
	}
	return m
}

// catalogOwner — пакет является собственным пакетом какого-либо приложения каталога.
func catalogOwner(pkg string) bool {
	for _, a := range Catalog {
		if appOwnPkgs(a)[pkg] {
			return true
		}
	}
	return false
}

// pkgFiles — файлы пакета из info/<pkg>.list (относительно root), без каталогов и без базы opkg.
func pkgFiles(root, pkg string) []string {
	b, err := os.ReadFile(filepath.Join(root, "opt/lib/opkg/info", pkg+".list"))
	if err != nil {
		return nil
	}
	prefix := strings.TrimSuffix(root, "/")
	var r []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if prefix != "" && prefix != "/" && strings.HasPrefix(l, prefix+"/") {
			l = l[len(prefix):]
		}
		l = strings.TrimPrefix(l, "/")
		if !strings.HasPrefix(l, "opt/") || strings.HasPrefix(l, "opt/lib/opkg/") {
			continue
		}
		st, err := os.Lstat(filepath.Join(root, l))
		if err != nil || st.IsDir() {
			continue
		}
		r = append(r, l)
	}
	return r
}

func listTime(root, pkg string) time.Time {
	st, err := os.Stat(filepath.Join(root, "opt/lib/opkg/info", pkg+".list"))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// mappedByOthers — библиотеку держат в памяти процессы, не принадлежащие приложению appID.
func mappedByOthers(root, appID string, files []string) bool {
	var libs []string
	for _, f := range files {
		if strings.HasPrefix(f, "opt/lib/") {
			libs = append(libs, filepath.Base(f))
		}
	}
	if len(libs) == 0 {
		return false
	}
	for _, p := range allProcs() {
		if p.pid == os.Getpid() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(ProcRoot, strconv.Itoa(p.pid), "maps"))
		if err != nil {
			continue
		}
		hit := false
		for _, lib := range libs {
			if strings.Contains(string(b), "/"+lib) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		if appOfProc(p) == appID || chainApp(p.pid) == appID {
			continue
		}
		// сам файл пакета может быть процессом приложения-потомка; chainApp уже учтён
		return true
	}
	_ = root
	return false
}
