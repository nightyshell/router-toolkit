package appcat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ManifestDir — манифесты установок (относительно root). Пишутся только при установке/обновлении/удалении.
var ManifestDir = "opt/var/lib/rtk/manifests"

// Manifest — что появилось при установке приложения (для чистого удаления, даже если файлы на USB пропали).
type Manifest struct {
	ID                string              `json:"id"`
	Inits             []string            `json:"inits,omitempty"`   // имена в opt/etc/init.d
	Repos             []string            `json:"repos,omitempty"`   // имена *.conf в opt/etc/opkg
	Pkgs              []string            `json:"pkgs,omitempty"`    // пакеты opkg
	Links             []string            `json:"links,omitempty"`   // симлинки (относительно root)
	USBDir            string              `json:"usb_dir,omitempty"` // <usb>/rtk-apps/<id>
	Panel             []string            `json:"panel,omitempty"`   // что добавила веб-панель z2k (init/пакеты), чтобы убрать при её удалении
	PanelPkg          []string            `json:"panel_pkgs,omitempty"`
	ExtraPaths        []string            `json:"extra_paths,omitempty"`         // найденные при установке пути вне Paths каталога
	LaterPkgs         []string            `json:"later_pkgs,omitempty"`          // пакеты, которые приложение доустановило само (перенесены на USB)
	LaterPending      []string            `json:"later_pending,omitempty"`       // опознанные доустановленные пакеты, ещё не перенесённые (USB недоступен)
	LaterFiles        []string            `json:"later_files,omitempty"`         // их файлы, перенесённые на USB
	LaterPkgFiles     map[string][]string `json:"later_pkg_files,omitempty"`     // файлы каждого доустановленного пакета
	LaterLoose        []string            `json:"later_loose,omitempty"`         // отдельные файлы приложения не из opkg, перенесённые на USB
	LaterLoosePending []string            `json:"later_loose_pending,omitempty"` // такие же файлы, ещё не перенесённые (USB недоступен)
	Updated           int64               `json:"updated"`
	InstalledAt       int64               `json:"installed_at,omitempty"` // когда rtk записал установку приложения (ставится один раз)
}

// protectedPkgs — базовые пакеты Entware/rtk: никогда не записываем и не удаляем.
var protectedPkgs = map[string]bool{
	"rtk": true, "dropbear": true, "busybox": true, "libc": true, "libgcc": true, "libstdcpp": true, "libpthread": true,
	"librt": true, "libdl": true, "entware-release": true, "opkg": true, "openssh-client": true, "openssh-sftp-server": true,
	"ca-bundle": true, "ca-certificates": true, "curl": true, "wget-ssl": true, "ldconfig": true, "findutils": true,
	"e2fsprogs": true, "fdisk": true, "lsblk": true, "blkid": true, "mount-utils": true, "swap-utils": true,
	"smartmontools": true, "dosfstools": true, "exfat-mkfs": true, "ntfs-3g-utils": true,
}

// protectedInits — скрипты, которые нельзя трогать при очистке.
func protectedInit(name string) bool {
	for _, p := range []string{"rtk", "dropbear", "rtk-wait-usb"} {
		b := name
		if len(b) > 3 && b[0] == 'S' {
			b = strings.TrimLeft(b[1:], "0123456789")
		}
		if b == p {
			return true
		}
	}
	return false
}

func manifestPath(root, id string) string { return filepath.Join(root, ManifestDir, id+".json") }

// LoadManifest читает манифест приложения.
func LoadManifest(root, id string) (Manifest, bool) {
	var m Manifest
	b, err := os.ReadFile(manifestPath(root, id))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return Manifest{}, false
	}
	return m, true
}

func saveManifest(root string, m Manifest) error {
	p := manifestPath(root, m.ID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	m.Updated = time.Now().Unix()
	b, err := json.Marshal(&m)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// snap — снимок системы до установки (без внешних процессов).
type snap struct {
	inits, repos, pkgs, links map[string]bool
	entries                   map[string]bool // кандидаты автообнаружения
}

func listNames(dir string, keep func(string) bool) map[string]bool {
	m := map[string]bool{}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if keep == nil || keep(e.Name()) {
			m[e.Name()] = true
		}
	}
	return m
}

func opkgPkgs(root string) map[string]bool {
	m := map[string]bool{}
	b, _ := os.ReadFile(filepath.Join(root, "opt/lib/opkg/status"))
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "Package: ") {
			m[strings.TrimSpace(l[9:])] = true
		}
	}
	return m
}

func takeSnap(root string, a App) snap {
	s := snap{
		inits:   listNames(filepath.Join(root, "opt/etc/init.d"), nil),
		repos:   listNames(filepath.Join(root, "opt/etc/opkg"), func(n string) bool { return strings.HasSuffix(n, ".conf") }),
		pkgs:    opkgPkgs(root),
		links:   map[string]bool{},
		entries: discoverEntries(root),
	}
	for _, l := range appSymlinks(root, a) {
		s.links[l] = true
	}
	return s
}

// appSymlinks — симлинки приложения: его пути и любые ссылки в opt/{,bin,sbin,etc,usr/bin}, ведущие в rtk-apps/<id>.
func appSymlinks(root string, a App) []string {
	seen := map[string]bool{}
	var r []string
	add := func(p string) {
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 && !seen[p] {
			seen[p] = true
			r = append(r, p)
		}
	}
	for _, rel := range appLinkPathsRoot(root, a) {
		add(filepath.Join(root, strings.TrimPrefix(rel, "/")))
	}
	for _, d := range []string{"opt", "opt/bin", "opt/sbin", "opt/etc", "opt/usr/bin", "opt/usr/sbin"} {
		for n := range listNames(filepath.Join(root, d), nil) {
			p := filepath.Join(root, d, n)
			if t, err := os.Readlink(p); err == nil && strings.Contains(t, "/rtk-apps/"+a.ID+"/") {
				add(p)
			}
		}
	}
	sort.Strings(r)
	return r
}

func diffNew(before, after map[string]bool, keep func(string) bool) []string {
	var r []string
	for n := range after {
		if !before[n] && (keep == nil || keep(n)) {
			r = append(r, n)
		}
	}
	sort.Strings(r)
	return r
}

func merge(a, b []string) []string {
	seen := map[string]bool{}
	var r []string
	for _, x := range append(append([]string{}, a...), b...) {
		if x != "" && !seen[x] {
			seen[x] = true
			r = append(r, x)
		}
	}
	sort.Strings(r)
	return r
}

// recordManifest дописывает в манифест всё, что появилось с момента снимка before.
// panel=true — изменения от установки веб-панели z2k (помечаются отдельно).
func recordManifest(root string, a App, before snap, usb string, panel bool) {
	after := takeSnap(root, a)
	_, hadManifest := LoadManifest(root, a.ID)
	m, _ := LoadManifest(root, a.ID)
	m.ID = a.ID
	if !hadManifest && !panel && m.InstalledAt == 0 {
		m.InstalledAt = time.Now().Unix() // только при первой записи: обновление и панель время не сдвигают
	}
	inits := diffNew(before.inits, after.inits, func(n string) bool { return !protectedInit(n) })
	repos := diffNew(before.repos, after.repos, nil)
	pkgs := diffNew(before.pkgs, after.pkgs, func(n string) bool { return !protectedPkgs[n] })
	var links []string
	for _, l := range appSymlinks(root, a) {
		if rel, err := filepath.Rel(root, l); err == nil {
			links = append(links, rel)
		}
	}
	m.Inits = merge(m.Inits, inits)
	m.Repos = merge(m.Repos, repos)
	m.Pkgs = merge(m.Pkgs, pkgs)
	m.Links = merge(m.Links, links)
	if before.entries != nil {
		m.ExtraPaths = merge(m.ExtraPaths, discoverNew(root, a, before.entries))
	}
	if panel {
		m.Panel = merge(m.Panel, inits)
		m.PanelPkg = merge(m.PanelPkg, pkgs)
	}
	if usb != "" {
		if fi, err := os.Stat(filepath.Join(usb, "rtk-apps", a.ID)); err == nil && fi.IsDir() {
			m.USBDir = filepath.Join(usb, "rtk-apps", a.ID)
		}
	}
	if m.USBDir == "" {
		for _, l := range m.Links {
			if t, err := os.Readlink(filepath.Join(root, l)); err == nil {
				if i := strings.Index(t, "/rtk-apps/"+a.ID); i >= 0 {
					m.USBDir = t[:i+len("/rtk-apps/"+a.ID)]
					break
				}
			}
		}
	}
	_ = saveManifest(root, m)
}

// otherManifestPkgs — пакеты и репозитории, записанные в манифестах других приложений.
func otherManifestUses(root, id string) (pkgs, repos map[string]bool) {
	pkgs, repos = map[string]bool{}, map[string]bool{}
	ents, _ := os.ReadDir(filepath.Join(root, ManifestDir))
	for _, e := range ents {
		oid := strings.TrimSuffix(e.Name(), ".json")
		if oid == id || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if m, ok := LoadManifest(root, oid); ok {
			for _, p := range m.Pkgs {
				pkgs[p] = true
			}
			for _, r := range m.Repos {
				repos[r] = true
			}
		}
	}
	return
}

func without(list []string, drop []string) []string {
	d := map[string]bool{}
	for _, x := range drop {
		d[x] = true
	}
	var r []string
	for _, x := range list {
		if !d[x] {
			r = append(r, x)
		}
	}
	return r
}

// removeManifestItems удаляет записанное в манифесте: init-скрипты (остановив), симлинки, пакеты и репозитории.
// danglingOnly — только битые ссылки или ссылки в rtk-apps/<id>.
func removeManifestItems(ctx context.Context, root string, a App, m Manifest, danglingOnly bool, out io.Writer) {
	initDir := filepath.Join(root, "opt/etc/init.d")
	for _, n := range m.Inits {
		if protectedInit(n) || strings.Contains(n, "/") {
			continue
		}
		p := filepath.Join(initDir, n)
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		step(ctx, out, "остановка и удаление %s", n)
		_ = RunOp(ctx, 30*time.Second, out, p, "stop")
		os.Remove(p)
	}
	for _, l := range m.Links {
		p := filepath.Join(root, l)
		st, err := os.Lstat(p)
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if danglingOnly {
			t, _ := os.Readlink(p)
			if !dangling(p) && !strings.Contains(t, "/rtk-apps/"+a.ID+"/") && !strings.HasSuffix(t, "/rtk-apps/"+a.ID) {
				continue
			}
		}
		os.Remove(p)
	}
	sharedPkgs, sharedRepos := otherManifestUses(root, a.ID)
	installed := opkgPkgs(root)
	for _, p := range m.Pkgs {
		if protectedPkgs[p] || sharedPkgs[p] || !installed[p] {
			continue
		}
		step(ctx, out, "opkg remove %s", p)
		_ = RunOp(ctx, 2*time.Minute, out, "opkg", "remove", p)
	}
	for _, r := range m.Repos {
		if sharedRepos[r] || strings.Contains(r, "/") {
			continue
		}
		os.Remove(filepath.Join(root, "opt/etc/opkg", r))
	}
	if m.USBDir != "" && filepath.Base(m.USBDir) == a.ID && filepath.Base(filepath.Dir(m.USBDir)) == "rtk-apps" {
		_ = os.RemoveAll(m.USBDir)
	}
}

// forgetPanel убирает из манифеста z2k то, что добавила веб-панель (если это не нужно другим приложениям).
func forgetPanel(root string) {
	m, ok := LoadManifest(root, "z2k")
	if !ok {
		return
	}
	m.Inits = without(m.Inits, m.Panel)
	_, shared := otherManifestUses(root, "z2k")
	_ = shared
	sharedPkgs, _ := otherManifestUses(root, "z2k")
	var drop []string
	for _, p := range m.PanelPkg {
		if !sharedPkgs[p] {
			drop = append(drop, p)
		}
	}
	m.Pkgs = without(m.Pkgs, drop)
	m.Panel, m.PanelPkg = nil, nil
	_ = saveManifest(root, m)
}

// HasLeftovers — приложение не установлено, но от него остались следы: битые ссылки на USB,
// осиротевшие init-скрипты или сохранённый манифест.
func HasLeftovers(root string, a App) bool {
	if Installed(root, a) {
		return false
	}
	if len(BrokenLinks(root, a)) > 0 || len(orphanInits(root, a)) > 0 {
		return true
	}
	_, ok := LoadManifest(root, a.ID)
	return ok
}

// LeftoverSummary — короткое перечисление следов (без путей).
func LeftoverSummary(root string, a App) string {
	var parts []string
	var inits []string
	for _, s := range orphanInits(root, a) {
		inits = append(inits, filepath.Base(s))
	}
	if len(inits) > 0 {
		parts = append(parts, "скрипты запуска: "+strings.Join(inits, ", "))
	}
	if n := len(BrokenLinks(root, a)); n > 0 {
		parts = append(parts, fmt.Sprintf("ссылки на пропавший USB: %d", n))
	}
	if _, ok := LoadManifest(root, a.ID); ok {
		parts = append(parts, "запись rtk об установке")
	}
	return strings.Join(parts, "; ")
}
