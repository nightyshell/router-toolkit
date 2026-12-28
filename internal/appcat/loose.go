package appcat

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Некоторые приложения каталога доустанавливают программы не через opkg, а просто кладут файл
// в /opt/bin или /opt/sbin (например, AWG Manager — awgm-wg-obfuscator-phobos). Такие файлы
// узнаются по началу имени и переносятся на USB к приложению так же, как доустановленные пакеты.
// В манифесте они записаны в LaterLoose (перенесены) и LaterLoosePending (USB был недоступен).

var looseDirs = []string{"opt/bin", "opt/sbin", "opt/lib"}

// loosePrefixes — начала имён файлов, которые принадлежат приложению.
func loosePrefixes(a App) []string {
	switch a.ID {
	case "awg-manager":
		return []string{"awgm-"}
	case "z2k":
		return []string{"z2k-"}
	}
	return nil
}

func looseMatch(a App, name string) bool {
	for _, p := range loosePrefixes(a) {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			return true
		}
	}
	return false
}

// looseOwner — приложение, которому принадлежит файл name в каталоге dir ("" — никакому).
func looseOwner(dir, name string) string {
	if !inSet(looseDirs, dir) {
		return ""
	}
	for _, a := range Catalog {
		if looseMatch(a, name) {
			return a.ID
		}
	}
	return ""
}

// looseSkip — файл самого приложения (уже переносится вместе с ним) или файл пакета opkg.
func looseSkip(root string, a App, rel string, own map[string]string) bool {
	for _, p := range AppPaths(root, a) {
		if strings.TrimPrefix(p, "/") == rel {
			return true
		}
	}
	if m, ok := LoadManifest(root, a.ID); ok && inSet(m.Links, rel) {
		return true
	}
	if own != nil {
		if _, ok := own[rel]; ok {
			return true // файл пакета opkg — им занимается слежение за opkg
		}
	}
	return false
}

// scanLoose — обычные файлы приложения в отслеживаемых каталогах, лежащие во встроенной памяти.
func scanLoose(root string, a App) []string {
	if len(loosePrefixes(a)) == 0 {
		return nil
	}
	own := opkgOwners(root)
	var r []string
	for _, d := range looseDirs {
		ents, err := os.ReadDir(filepath.Join(root, d))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !looseMatch(a, e.Name()) {
				continue
			}
			rel := d + "/" + e.Name()
			st, err := os.Lstat(filepath.Join(root, rel))
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			if looseSkip(root, a, rel, own) {
				continue
			}
			r = append(r, rel)
		}
	}
	sort.Strings(r)
	return r
}

// MoveLooseFiles переносит отдельные файлы приложения на USB и записывает их в манифест.
func MoveLooseFiles(root string, a App, rels []string, out io.Writer) (int, error) {
	if len(rels) == 0 {
		return 0, nil
	}
	m, _ := LoadManifest(root, a.ID)
	m.ID = a.ID
	usbDir := appUSBDir(root, a)
	moved := 0
	for _, rel := range rels {
		if usbDir == "" {
			if st, err := os.Lstat(filepath.Join(root, rel)); err == nil && st.Mode().IsRegular() {
				m.LaterLoosePending = merge(m.LaterLoosePending, []string{rel})
			}
			continue
		}
		ok, err := moveFile(root, usbDir, rel)
		if err != nil {
			_ = saveManifest(root, m)
			return moved, fmt.Errorf("перенос %s: %w", rel, err)
		}
		if ok {
			moved++
		}
		if ok || linkTargetOurs(root, usbDir, rel) {
			m.LaterLoose = merge(m.LaterLoose, []string{rel})
			m.LaterFiles = merge(m.LaterFiles, []string{rel})
			m.LaterLoosePending = without(m.LaterLoosePending, []string{rel})
		}
	}
	if err := saveManifest(root, m); err != nil {
		return moved, err
	}
	if moved > 0 && out != nil {
		fmt.Fprintf(out, "▶ %s: на USB перенесено доустановленных файлов: %d (%s)\n", a.Name, moved, strings.Join(rels, ", "))
	}
	return moved, nil
}

// HandleLooseFile — в отслеживаемом каталоге появился или был перезаписан файл name.
func HandleLooseFile(root, dir, name string, out io.Writer) {
	id := looseOwner(dir, name)
	if id == "" {
		return
	}
	a, ok := Find(id)
	if !ok {
		return
	}
	rel := dir + "/" + name
	st, err := os.Lstat(filepath.Join(root, rel))
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	if looseSkip(root, a, rel, opkgOwners(root)) {
		return
	}
	m, ok := LoadManifest(root, a.ID)
	if !ok || m.USBDir == "" {
		return // приложение не на USB — переносить некуда
	}
	_, _ = MoveLooseFiles(root, a, []string{rel}, out)
}

// reconcileLoose доделывает отложенное для отдельных файлов: переносит записанные файлы,
// которые после обновления снова оказались обычными файлами во встроенной памяти.
func reconcileLoose(root string, out io.Writer) {
	for _, a := range Catalog {
		m, ok := LoadManifest(root, a.ID)
		if !ok || (len(m.LaterLoose) == 0 && len(m.LaterLoosePending) == 0) {
			continue
		}
		if appUSBDir(root, a) == "" {
			continue
		}
		var todo []string
		todo = append(todo, m.LaterLoosePending...)
		for _, rel := range m.LaterLoose {
			if st, err := os.Lstat(filepath.Join(root, rel)); err == nil && st.Mode().IsRegular() {
				todo = append(todo, rel)
			}
		}
		if len(todo) > 0 {
			_, _ = MoveLooseFiles(root, a, merge(nil, todo), out)
		}
	}
}

// looseCandidates — уже лежащие во встроенной памяти отдельные файлы приложения для кнопки
// «Перенести доустановленное на USB».
func looseCandidates(root string, a App) []LaterCandidate {
	m, ok := LoadManifest(root, a.ID)
	if !ok || m.USBDir == "" {
		return nil
	}
	var r []LaterCandidate
	for _, rel := range scanLoose(root, a) {
		c := LaterCandidate{Pkg: rel, Files: []string{rel}}
		if fi, err := os.Lstat(filepath.Join(root, rel)); err == nil {
			c.Bytes = fi.Size()
		}
		r = append(r, c)
	}
	return r
}

// isLooseCandidate — имя из списка кандидатов — путь отдельного файла.
func isLooseCandidate(s string) bool {
	for _, d := range looseDirs {
		if strings.HasPrefix(s, d+"/") {
			return true
		}
	}
	return false
}

// MoveLaterCandidates переносит выбранное кнопкой: пакеты opkg и отдельные файлы.
func MoveLaterCandidates(root string, a App, names []string, out io.Writer) (int, error) {
	var pkgs, files []string
	for _, n := range names {
		if isLooseCandidate(n) {
			files = append(files, n)
		} else {
			pkgs = append(pkgs, n)
		}
	}
	moved, err := MoveLaterPkgs(root, a, pkgs, out)
	n2, err2 := MoveLooseFiles(root, a, files, out)
	if err == nil {
		err = err2
	}
	return moved + n2, err
}
