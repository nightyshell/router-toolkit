package appcat

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LaterPkgs в манифесте — пакеты, которые приложение доустановило само; LaterFiles — их файлы,
// перенесённые на USB (относительно root). LaterPending — опознанные пакеты, которые ещё не перенесены
// (USB был недоступен).

// appUSBDir — каталог приложения на USB, если приложение туда перенесено и USB сейчас доступен.
func appUSBDir(root string, a App) string {
	m, ok := LoadManifest(root, a.ID)
	if !ok || m.USBDir == "" {
		return ""
	}
	if fi, err := os.Stat(m.USBDir); err != nil || !fi.IsDir() {
		return ""
	}
	if !linked(root, AppPaths(root, a)) {
		return ""
	}
	return m.USBDir
}

func inSet(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// otherManifestLater — пакеты, записанные за другими приложениями.
func claimedByOther(root, id, pkg string) bool {
	ents, _ := os.ReadDir(filepath.Join(root, ManifestDir))
	for _, e := range ents {
		oid := strings.TrimSuffix(e.Name(), ".json")
		if oid == id || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if m, ok := LoadManifest(root, oid); ok {
			if inSet(m.Pkgs, pkg) || inSet(m.LaterPkgs, pkg) || inSet(m.LaterPending, pkg) {
				return true
			}
		}
	}
	return false
}

// eligible — пакет можно отнести к приложению: не базовый, не пакет каталога, не чужой.
// catalogInstalledSeparately — пакет другого приложения каталога, поставленный через каталог rtk
// (есть его собственный манифест): им управляет его собственная установка.
func catalogInstalledSeparately(root string, a App, pkg string) bool {
	for _, c := range Catalog {
		if c.ID != a.ID && appOwnPkgs(c)[pkg] {
			if _, ok := LoadManifest(root, c.ID); ok {
				return true
			}
		}
	}
	return false
}

// eligibleWhy — почему пакет нельзя отнести к приложению ("" — можно).
// Пакет другого приложения каталога (например, firc, поставленный AWG Manager как зависимость)
// можно отнести к приложению, если тот не ставился через каталог rtk.
func eligibleWhy(root string, a App, pkg string, st pkgStatus) string {
	if protectedPkgs[pkg] {
		return "базовый пакет"
	}
	if appOwnPkgs(a)[pkg] {
		return "пакет самого приложения"
	}
	if catalogInstalledSeparately(root, a, pkg) {
		return "приложение каталога, поставленное отдельно через rtk"
	}
	if claimedByOther(root, a.ID, pkg) {
		return "уже записан за другим приложением"
	}
	if _, installed := st[pkg]; !installed {
		return "не установлен"
	}
	return ""
}

func eligible(root string, a App, pkg string, st pkgStatus) bool {
	return eligibleWhy(root, a, pkg, st) == ""
}

// safeForApp — пакет не нужен никому, кроме приложения и пакетов allowed.
func safeForApp(root string, a App, pkg string, allowed map[string]bool, st pkgStatus) bool {
	own := appOwnPkgs(a)
	for _, u := range st.reverseUsers(pkg) {
		if allowed[u] || own[u] {
			continue
		}
		return false
	}
	if mappedByOthers(root, a.ID, pkgFiles(root, pkg)) {
		return false
	}
	return true
}

// withDeps добавляет к набору зависимости, которые нужны только этому набору и приложению
// и (если задано окно) поставлены одновременно с ним.
func withDeps(root string, a App, seed []string, st pkgStatus, sameTimeAs time.Time, only map[string]bool) []string {
	set := map[string]bool{}
	for _, p := range seed {
		set[p] = true
	}
	for changed := true; changed; {
		changed = false
		for p := range set {
			for _, d := range st[p] {
				if set[d] || !eligible(root, a, d, st) {
					continue
				}
				if only != nil && !only[d] {
					continue // при установке на лету — только пакеты этой же установки
				}
				if !sameTimeAs.IsZero() {
					dt := listTime(root, d).Sub(sameTimeAs)
					if dt < -3*time.Minute || dt > 3*time.Minute {
						continue
					}
				}
				// зависимости проверяем относительно набора вместе с кандидатом
				trial := map[string]bool{d: true}
				for k := range set {
					trial[k] = true
				}
				if safeForApp(root, a, d, trial, st) {
					set[d] = true
					changed = true
				}
			}
		}
	}
	var r []string
	for p := range set {
		r = append(r, p)
	}
	sort.Strings(r)
	return r
}

// moveFile переносит один файл в usbDir/<rel> и оставляет симлинк. Уже перенесённый файл пропускается.
func moveFile(root, usbDir, rel string) (bool, error) {
	src := filepath.Join(root, rel)
	st, err := os.Lstat(src)
	if err != nil || st.IsDir() {
		return false, nil
	}
	dst := filepath.Join(usbDir, rel)
	if st.Mode()&os.ModeSymlink != 0 {
		t, _ := os.Readlink(src)
		if t == dst {
			return false, nil
		}
		return false, nil // чужая или относительная ссылка — не трогаем
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	tmp := dst + ".rtk-new"
	_ = os.RemoveAll(tmp)
	if err := copyPath(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil { // атомарно заменяет прежнюю копию (после обновления пакета)
		_ = os.RemoveAll(tmp)
		return false, err
	}
	bak := src + ".rtk-moving"
	_ = os.RemoveAll(bak)
	if err := os.Rename(src, bak); err != nil {
		return false, err
	}
	if err := os.Symlink(dst, src); err != nil {
		_ = os.Rename(bak, src)
		return false, err
	}
	_ = os.Remove(bak)
	return true, nil
}

// linkTargetOurs — файл уже симлинк в каталог приложения на USB.
func linkTargetOurs(root, usbDir, rel string) bool {
	p := filepath.Join(root, rel)
	st, err := os.Lstat(p)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false
	}
	t, _ := os.Readlink(p)
	return strings.HasPrefix(t, usbDir+"/")
}

// keepInternal — небольшие файлы в /opt/etc (настройки, init-скрипты, хуки /opt/etc/ndm/*.d):
// они должны быть на месте, даже если USB недоступен, поэтому на USB не переносятся.
func keepInternal(rel string) bool {
	return strings.HasPrefix(rel, "opt/etc/")
}

// MoveLaterPkgs записывает пакеты за приложением и переносит их файлы на USB.
// Возвращает число перенесённых файлов.
func MoveLaterPkgs(root string, a App, pkgs []string, out io.Writer) (int, error) {
	if len(pkgs) == 0 {
		return 0, nil
	}
	m, _ := LoadManifest(root, a.ID)
	m.ID = a.ID
	usbDir := appUSBDir(root, a)
	moved := 0
	for _, pkg := range pkgs {
		files := pkgFiles(root, pkg)
		if usbDir == "" {
			m.LaterPending = merge(m.LaterPending, []string{pkg})
			continue
		}
		for _, f := range files {
			if keepInternal(f) {
				continue // настройки, init-скрипты и хуки ndm остаются во встроенной памяти
			}
			ok, err := moveFile(root, usbDir, f)
			if err != nil {
				_ = saveManifest(root, m)
				return moved, fmt.Errorf("перенос %s: %w", f, err)
			}
			if ok {
				moved++
			}
			if ok || linkTargetOurs(root, usbDir, f) {
				m.LaterFiles = merge(m.LaterFiles, []string{f})
				if m.LaterPkgFiles == nil {
					m.LaterPkgFiles = map[string][]string{}
				}
				m.LaterPkgFiles[pkg] = merge(m.LaterPkgFiles[pkg], []string{f})
			}
		}
		m.LaterPkgs = merge(m.LaterPkgs, []string{pkg})
		m.LaterPending = without(m.LaterPending, []string{pkg})
	}
	if err := saveManifest(root, m); err != nil {
		return moved, err
	}
	if moved > 0 && out != nil {
		fmt.Fprintf(out, "▶ %s: на USB перенесено файлов доустановленных пакетов: %d (%s)\n", a.Name, moved, strings.Join(pkgs, ", "))
	}
	return moved, nil
}

// HandlePkgChanges — реакция на изменения в базе opkg. changed — пакеты, чей .list появился или изменился,
// removed — чьи .list удалены, apps — приложения, которые запускали opkg во время этих изменений.
func HandlePkgChanges(root string, changed, removed []string, apps map[string]bool, out io.Writer) {
	// удалённые пакеты: убрать из манифестов и стереть их копии на USB
	for _, pkg := range removed {
		for _, a := range Catalog {
			m, ok := LoadManifest(root, a.ID)
			if !ok || (!inSet(m.LaterPkgs, pkg) && !inSet(m.LaterPending, pkg)) {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, "opt/lib/opkg/info", pkg+".list")); err == nil {
				continue // переустановлен
			}
			dropLaterFiles(root, &m, m.LaterPkgFiles[pkg])
			delete(m.LaterPkgFiles, pkg)
			m.LaterPkgs = without(m.LaterPkgs, []string{pkg})
			m.LaterPending = without(m.LaterPending, []string{pkg})
			_ = saveManifest(root, m)
		}
	}
	st := readStatus(root)
	changedSet := map[string]bool{}
	for _, p := range changed {
		changedSet[p] = true
	}
	for _, pkg := range changed {
		// обновление уже записанного пакета: opkg мог положить новые файлы во встроенную память
		owned := false
		for _, a := range Catalog {
			m, ok := LoadManifest(root, a.ID)
			if ok && (inSet(m.LaterPkgs, pkg) || inSet(m.LaterPending, pkg)) {
				owned = true
				_, _ = MoveLaterPkgs(root, a, []string{pkg}, out)
			}
		}
		if owned {
			continue // уже записан: перенесён повторно выше, если файлы вернулись
		}
		if len(apps) != 1 {
			if len(apps) == 0 {
				log.Printf("opkg: %s не перенесён: не видно, что его поставило приложение каталога (поставлен вручную или rtk)", pkg)
			} else {
				log.Printf("opkg: %s не перенесён: opkg запускали несколько приложений (%d)", pkg, len(apps))
			}
			continue
		}
		var a App
		for id := range apps {
			a, _ = Find(id)
		}
		if a.ID == "" {
			continue
		}
		if why := eligibleWhy(root, a, pkg, st); why != "" {
			log.Printf("opkg: %s не перенесён к %s: %s", pkg, a.Name, why)
			continue
		}
		set := withDeps(root, a, []string{pkg}, st, time.Time{}, changedSet)
		// сам пакет тоже не должен быть нужен кому-то снаружи
		allowed := map[string]bool{}
		for _, p := range set {
			allowed[p] = true
		}
		if m, ok := LoadManifest(root, a.ID); ok {
			for _, p := range append(append([]string{}, m.LaterPkgs...), m.LaterPending...) {
				allowed[p] = true
			}
		}
		for _, p := range changed {
			if eligible(root, a, p, st) {
				allowed[p] = true // пакеты этой же установки
			}
		}
		var keep []string
		for _, p := range set {
			if safeForApp(root, a, p, allowed, st) || p != pkg {
				keep = append(keep, p)
			}
		}
		if !safeForApp(root, a, pkg, allowed, st) {
			// сам пакет нужен другим — не трогаем всю группу
			log.Printf("opkg: %s не перенесён к %s: нужен другим установленным пакетам или его библиотеки держат чужие процессы", pkg, a.Name)
			continue
		}
		if mm, ok := LoadManifest(root, a.ID); !ok || mm.USBDir == "" {
			log.Printf("opkg: %s не перенесён к %s: приложение не на USB", pkg, a.Name)
			continue // приложение не на USB — переносить некуда
		}
		for _, d := range st[pkg] {
			if !inSet(keep, d) && changedSet[d] {
				if why := eligibleWhy(root, a, d, st); why != "" {
					log.Printf("opkg: %s (зависимость %s) не перенесён к %s: %s", d, pkg, a.Name, why)
				} else if !safeForApp(root, a, d, allowed, st) {
					log.Printf("opkg: %s (зависимость %s) не перенесён к %s: нужен другим пакетам", d, pkg, a.Name)
				}
			}
		}
		if appUSBDir(root, a) == "" {
			log.Printf("opkg: %s: USB приложения %s сейчас недоступен — перенос отложен", pkg, a.Name)
		}
		// если USB сейчас недоступен, MoveLaterPkgs запишет пакеты как отложенные
		_, _ = MoveLaterPkgs(root, a, keep, out)
	}
	ReconcileLater(root, out)
}

// ReconcileLater доделывает отложенное: переносит записанные пакеты, чьи файлы снова оказались
// во встроенной памяти (после обновления пакета или когда USB был недоступен).
func ReconcileLater(root string, out io.Writer) {
	defer reconcileLoose(root, out)
	for _, a := range Catalog {
		m, ok := LoadManifest(root, a.ID)
		if !ok || (len(m.LaterPkgs) == 0 && len(m.LaterPending) == 0) {
			continue
		}
		if appUSBDir(root, a) == "" {
			continue
		}
		var todo []string
		todo = append(todo, m.LaterPending...)
		for _, pkg := range m.LaterPkgs {
			for _, f := range pkgFiles(root, pkg) {
				if keepInternal(f) {
					continue // такие файлы намеренно остаются во встроенной памяти
				}
				if st, err := os.Lstat(filepath.Join(root, f)); err == nil && st.Mode().IsRegular() {
					todo = append(todo, pkg)
					break
				}
			}
		}
		if len(todo) > 0 {
			_, _ = MoveLaterPkgs(root, a, merge(nil, todo), out)
		}
	}
}

// markedByApp — в каталоге одного из файлов пакета лежит файл с приставкой приложения
// (awgm-… или .awgm-… для AWG Manager, z2k-… для z2k): приложение само управляет этим пакетом.
func markedByApp(root string, a App, pkg string) bool {
	prefs := loosePrefixes(a)
	if len(prefs) == 0 {
		return false
	}
	dirs := map[string]bool{}
	for _, f := range pkgFiles(root, pkg) {
		if !strings.HasPrefix(f, "opt/lib/opkg/") {
			dirs[filepath.Dir(f)] = true
		}
	}
	for d := range dirs {
		ents, _ := os.ReadDir(filepath.Join(root, d))
		for _, e := range ents {
			name := strings.TrimPrefix(e.Name(), ".")
			for _, p := range prefs {
				if strings.HasPrefix(name, p) && len(name) > len(p) {
					return true
				}
			}
		}
	}
	return false
}

// LaterCandidate — пакет, который приложение доустановило раньше и который можно перенести.
type LaterCandidate struct {
	Pkg   string
	Files []string
	Bytes int64
}

// ExistingLaterCandidates — уже установленные пакеты, поставленные приложением (по работающим процессам:
// программа пакета запущена самим приложением), плюс их зависимости, поставленные в то же время.
//
// Правила (строгие, чтобы не предлагать чужое):
//   - пакет поставлен позже самого приложения;
//   - программа-кандидат запущена приложением, и сам пакет никому, кроме набора, не нужен;
//   - библиотека добавляется, только если каждый установленный пакет, который от неё зависит,
//     входит в набор кандидатов, и каждый процесс, который держит её в памяти, — программа
//     из пакета-кандидата (или само приложение).
func ExistingLaterCandidates(root string, a App) []LaterCandidate {
	m, haveManifest := LoadManifest(root, a.ID)
	st := readStatus(root)
	own := opkgOwners(root)
	appTime := appInstallTime(root, a, m, haveManifest)
	procs := allProcs()

	pkgOf := func(p procEntry) string {
		if p.exe == "" {
			return ""
		}
		prefix := strings.TrimSuffix(root, "/") + "/"
		rel := strings.TrimPrefix(p.exe, prefix)
		rel = strings.TrimPrefix(rel, "/")
		if pkg, ok := ownerOf(own, rel); ok {
			return pkg
		}
		exe := p.exe
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		if i := strings.Index(exe, "/rtk-apps/"); i >= 0 {
			rest := exe[i+len("/rtk-apps/"):]
			if j := strings.Index(rest, "/"); j >= 0 {
				if pkg, ok := ownerOf(own, rest[j+1:]); ok {
					return pkg
				}
			}
		}
		return ""
	}

	// программы, запущенные приложением
	launched := map[string]bool{}
	for _, p := range procs {
		if p.exe == "" || appOfProc(p) != "" {
			continue
		}
		pkg := pkgOf(p)
		if pkg == "" {
			continue
		}
		if chainApp(p.pid) == a.ID || parentApp(p) == a.ID {
			launched[pkg] = true
		}
	}
	// другое приложение каталога, поставленное этим приложением не через rtk (например, firc
	// для «AWGM Route»): своей службы может не быть или её запускает init, поэтому процесса не ждём.
	// Признак того, что пакет поставило именно это приложение, — файл с его приставкой
	// (awgm-…, .awgm-…) в каталоге файлов пакета, например /opt/etc/firc/awgm-ext.json.
	// Без такого признака чужое приложение каталога, поставленное вручную, не предлагается.
	for _, c := range Catalog {
		if c.ID == a.ID {
			continue
		}
		for pkg := range appOwnPkgs(c) {
			if _, ok := st[pkg]; ok && markedByApp(root, a, pkg) {
				launched[pkg] = true
			}
		}
	}

	afterApp := func(pkg string) bool {
		if appTime.IsZero() {
			return true // время установки приложения неизвестно — решают остальные проверки
		}
		t := pkgInstallTime(root, pkg)
		return !t.IsZero() && t.After(appTime)
	}
	recorded := func(pkg string) bool {
		return inSet(m.Pkgs, pkg) || inSet(m.PanelPkg, pkg) || inSet(m.LaterPkgs, pkg)
	}

	cand := map[string]bool{}
	for pkg := range launched {
		if recorded(pkg) || !eligible(root, a, pkg, st) || !afterApp(pkg) {
			continue
		}
		cand[pkg] = true
	}
	// программа не должна быть нужна никому вне набора (например, lighttpd нужен lighttpd-mod-cgi)
	for changed := true; changed; {
		changed = false
		for pkg := range cand {
			if !safeForApp(root, a, pkg, cand, st) {
				delete(cand, pkg)
				changed = true
			}
		}
	}

	// библиотеки: только зависимости кандидатов, нужные только кандидатам
	for changed := true; changed; {
		changed = false
		for p := range cand {
			for _, d := range st[p] {
				if cand[d] || recorded(d) || !eligible(root, a, d, st) || !afterApp(d) {
					continue
				}
				dt := listTime(root, d).Sub(listTime(root, p))
				if dt < -3*time.Minute || dt > 3*time.Minute {
					continue
				}
				users := st.reverseUsers(d)
				ok := len(users) > 0
				for _, u := range users {
					if !cand[u] {
						ok = false
					}
				}
				if !ok || mappedOutsideCandidates(root, a.ID, d, cand, pkgOf) || mappedByOthers(root, a.ID, pkgFiles(root, d)) {
					continue
				}
				cand[d] = true
				changed = true
			}
		}
	}

	var r []LaterCandidate
	for p := range cand {
		c := LaterCandidate{Pkg: p, Files: pkgFiles(root, p)}
		for _, f := range c.Files {
			if fi, err := os.Lstat(filepath.Join(root, f)); err == nil && fi.Mode().IsRegular() {
				c.Bytes += fi.Size()
			}
		}
		r = append(r, c)
	}
	sort.Slice(r, func(i, j int) bool { return r[i].Pkg < r[j].Pkg })
	r = append(r, looseCandidates(root, a)...)
	sort.Slice(r, func(i, j int) bool { return r[i].Pkg < r[j].Pkg })
	return r
}

// appInstallTime — когда установлено приложение: записанное время, иначе время пакета приложения,
// иначе время последней записи манифеста (не раньше установки). Нулевое — неизвестно.
func appInstallTime(root string, a App, m Manifest, have bool) time.Time {
	if m.InstalledAt > 0 {
		return time.Unix(m.InstalledAt, 0)
	}
	if a.Pkg != "" {
		if t := pkgInstallTime(root, a.Pkg); !t.IsZero() {
			return t
		}
	}
	if have {
		if fi, err := os.Stat(manifestPath(root, a.ID)); err == nil {
			return fi.ModTime()
		}
	}
	return time.Time{}
}

// pkgInstallTime — время установки пакета: Installed-Time из базы opkg, иначе время файла .list.
func pkgInstallTime(root, pkg string) time.Time {
	b, _ := os.ReadFile(filepath.Join(root, "opt/lib/opkg/status"))
	cur := ""
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(l, "Package: "):
			cur = strings.TrimSpace(l[9:])
		case strings.HasPrefix(l, "Installed-Time: ") && cur == pkg:
			var sec int64
			if _, err := fmt.Sscanf(strings.TrimSpace(l[16:]), "%d", &sec); err == nil && sec > 0 {
				return time.Unix(sec, 0)
			}
		}
	}
	return listTime(root, pkg)
}

// mappedOutsideCandidates — библиотеку пакета держат в памяти процессы, которые не являются
// программами из пакетов-кандидатов и не принадлежат самому приложению.
func mappedOutsideCandidates(root, appID, pkg string, cand map[string]bool, pkgOf func(procEntry) string) bool {
	var libs []string
	for _, f := range pkgFiles(root, pkg) {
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
		if cand[pkgOf(p)] || appOfProc(p) == appID {
			continue
		}
		return true
	}
	return false
}

func parentApp(p procEntry) string {
	if p.ppid <= 1 {
		return ""
	}
	return chainApp(p.ppid)
}

// RemoveLaterPkgs удаляет доустановленные приложением пакеты при удалении приложения.
// Пакет остаётся, если от него зависит что-то установленное, кроме самого приложения и его пакетов.
func RemoveLaterPkgs(ctx context.Context, root string, a App, out io.Writer) {
	m, ok := LoadManifest(root, a.ID)
	if !ok {
		return
	}
	all := merge(m.LaterPkgs, m.LaterPending)
	removed := map[string]bool{}
	for pass := 0; pass < len(all)+1; pass++ {
		st := readStatus(root)
		progress := false
		for _, pkg := range all {
			if removed[pkg] || protectedPkgs[pkg] {
				continue
			}
			if _, inst := st[pkg]; !inst {
				removed[pkg] = true
				continue
			}
			blocked := false
			for _, u := range st.reverseUsers(pkg) {
				if !inSet(all, u) && !appOwnPkgs(a)[u] {
					blocked = true
				}
			}
			if blocked {
				continue
			}
			if out != nil {
				fmt.Fprintf(out, "▶ opkg remove %s (доустановлен %s)\n", pkg, a.Name)
			}
			_ = RunOp(ctx, 2*time.Minute, out, "opkg", "remove", pkg)
			removed[pkg] = true
			progress = true
		}
		if !progress {
			break
		}
	}
	// копии на USB и оставшиеся симлинки
	for _, f := range m.LaterFiles {
		if stillUsed(root, f) {
			continue
		}
		if m.USBDir != "" {
			_ = os.Remove(filepath.Join(m.USBDir, f))
		}
		p := filepath.Join(root, f)
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
			if t, _ := os.Readlink(p); m.USBDir != "" && strings.HasPrefix(t, m.USBDir+"/") {
				_ = os.Remove(p)
			}
		}
	}
	// отдельные файлы, которые ещё не были перенесены (USB был недоступен)
	for _, f := range m.LaterLoosePending {
		p := filepath.Join(root, f)
		if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() && isLooseCandidate(f) {
			_ = os.Remove(p)
		}
	}
}

// dropLaterFiles удаляет копии файлов на USB и битые симлинки на них.
func dropLaterFiles(root string, m *Manifest, files []string) {
	for _, f := range files {
		if m.USBDir != "" {
			_ = os.Remove(filepath.Join(m.USBDir, f))
		}
		p := filepath.Join(root, f)
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 && dangling(p) {
			_ = os.Remove(p)
		}
	}
	m.LaterFiles = without(m.LaterFiles, files)
}

// stillUsed — файл остался на месте и не битая ссылка: пакет не удалён (нужен другим).
func stillUsed(root, f string) bool {
	p := filepath.Join(root, f)
	_, err := os.Stat(p)
	return err == nil
}
