package appcat

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Автообнаружение файлов приложения вне списка Paths: установщики кладут свои каталоги и бинарники
// в разные места /opt. Снимок имён делается только при установке/обновлении/переносе (без процессов).

var (
	discoverTopSkip = map[string]bool{"bin": true, "sbin": true, "etc": true, "lib": true, "usr": true, "var": true,
		"tmp": true, "share": true, "include": true, "libexec": true, "home": true, "root": true}
	discoverSubSkip = map[string]bool{"rtk": true, "opkg": true, "man": true, "doc": true, "locale": true, "terminfo": true}
	binDirs         = []string{"opt/bin", "opt/sbin", "opt/usr/bin", "opt/usr/sbin"}
	protectedBins   = map[string]bool{"rtk": true, "rtk.bak": true, "dropbear": true, "dropbearkey": true, "sh": true,
		"busybox": true, "opkg": true, "opkg-cl": true, "curl": true, "wget": true, "lighttpd": true, "ash": true,
		"bash": true, "ssh": true, "scp": true, "sftp-server": true, "find": true, "tar": true, "gzip": true}
)

// discoverEntries — кандидаты: относительные пути (от root) каталогов и обычных файлов в отслеживаемых местах.
func discoverEntries(root string) map[string]bool {
	out := map[string]bool{}
	scan := func(dir string, skip map[string]bool, dirsOnly bool) {
		ents, _ := os.ReadDir(filepath.Join(root, dir))
		for _, e := range ents {
			n := e.Name()
			if skip[n] || strings.HasPrefix(n, ".") {
				continue
			}
			p := filepath.Join(root, dir, n)
			st, err := os.Lstat(p)
			if err != nil {
				continue
			}
			if dirsOnly {
				if st.IsDir() {
					out[dir+"/"+n] = true
				}
				continue
			}
			// бинарники: только обычные файлы (симлинки — ссылки opkg/busybox или уже перенесённые)
			if st.Mode().IsRegular() && !protectedBins[n] {
				out[dir+"/"+n] = true
			}
		}
	}
	scan("opt", discoverTopSkip, true)
	scan("opt/share", discoverSubSkip, true)
	scan("opt/var/lib", discoverSubSkip, true)
	for _, d := range binDirs {
		scan(d, nil, false)
	}
	return out
}

// opkgOwners — файл (относительно root) → пакет opkg, по opt/lib/opkg/info/*.list.
func opkgOwners(root string) map[string]string {
	own := map[string]string{}
	dir := filepath.Join(root, "opt/lib/opkg/info")
	ents, _ := os.ReadDir(dir)
	prefix := strings.TrimSuffix(root, "/")
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".list") {
			continue
		}
		pkg := strings.TrimSuffix(e.Name(), ".list")
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if l == "" {
				continue
			}
			if prefix != "" && prefix != "/" && strings.HasPrefix(l, prefix+"/") {
				l = l[len(prefix):]
			}
			l = strings.TrimPrefix(l, "/")
			own[strings.TrimSuffix(l, "/")] = pkg
		}
	}
	return own
}

// discoverNew — новые с момента снимка пути, принадлежащие приложению.
func discoverNew(root string, a App, before map[string]bool) []string {
	after := discoverEntries(root)
	own := opkgOwners(root)
	appPkg := map[string]bool{}
	for _, p := range append([]string{a.Pkg}, a.AltPkgs...) {
		if p != "" {
			appPkg[p] = true
		}
	}
	known := map[string]bool{}
	for _, p := range append(append([]string{}, a.Paths...), a.PreLink...) {
		known[strings.TrimPrefix(p, "/")] = true
	}
	var out []string
	for p := range after {
		if before[p] || known[p] {
			continue
		}
		if pkg, ok := ownerOf(own, p); ok && !appPkg[pkg] {
			continue // файл пакета opkg (зависимость или чужой) — остаётся на месте
		}
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ownerOf — пакет, которому принадлежит путь или каталог, внутри которого он лежит.
func ownerOf(own map[string]string, p string) (string, bool) {
	for q := p; q != "" && q != "opt"; {
		if pkg, ok := own[q]; ok {
			return pkg, true
		}
		i := strings.LastIndex(q, "/")
		if i < 0 {
			break
		}
		q = q[:i]
	}
	return "", false
}

// AppPaths — пути приложения: заданные в каталоге плюс найденные при установке (из манифеста).
func AppPaths(root string, a App) []string {
	paths := append([]string{}, a.Paths...)
	if m, ok := LoadManifest(root, a.ID); ok {
		paths = merge(paths, m.ExtraPaths)
	}
	return paths
}
