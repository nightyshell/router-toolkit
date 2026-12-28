package appcat

import (
	"os"
	"path/filepath"
	"testing"
)

type fakePkg struct {
	name, deps string
	files      []string
}

func setupRoot(t *testing.T, pkgs []fakePkg) string {
	root := t.TempDir()
	for _, d := range []string{"opt/lib/opkg/info", "opt/bin", "opt/lib", ManifestDir} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var status string
	for _, p := range pkgs {
		status += "Package: " + p.name + "\nStatus: install ok installed\n"
		if p.deps != "" {
			status += "Depends: " + p.deps + "\n"
		}
		status += "\n"
		var list string
		for _, f := range p.files {
			full := filepath.Join(root, f)
			_ = os.MkdirAll(filepath.Dir(full), 0o755)
			if err := os.WriteFile(full, []byte("x-"+p.name), 0o755); err != nil {
				t.Fatal(err)
			}
			list += "/" + f + "\n"
		}
		_ = os.WriteFile(filepath.Join(root, "opt/lib/opkg/info", p.name+".list"), []byte(list), 0o644)
	}
	_ = os.WriteFile(filepath.Join(root, "opt/lib/opkg/status"), []byte(status), 0o644)
	return root
}

func fakeProc(t *testing.T, procs map[string][3]string) {
	dir := t.TempDir()
	for pid, v := range procs { // ppid, exe, cmdline (args separated by |)
		d := filepath.Join(dir, pid)
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "status"), []byte("Name:\tx\nPPid:\t"+v[0]+"\n"), 0o644)
		if v[1] != "" {
			_ = os.Symlink(v[1], filepath.Join(d, "exe"))
		}
		cmd := ""
		for _, a := range splitPipe(v[2]) {
			cmd += a + "\x00"
		}
		_ = os.WriteFile(filepath.Join(d, "cmdline"), []byte(cmd), 0o644)
		_ = os.WriteFile(filepath.Join(d, "maps"), nil, 0o644)
	}
	old := ProcRoot
	ProcRoot = dir
	t.Cleanup(func() { ProcRoot = old })
}

func splitPipe(s string) []string {
	var r []string
	cur := ""
	for _, c := range s {
		if c == '|' {
			r = append(r, cur)
			cur = ""
		} else {
			cur += string(c)
		}
	}
	if cur != "" {
		r = append(r, cur)
	}
	return r
}

func usbApp(t *testing.T, root, id string) string {
	usb := filepath.Join(root, "usb")
	dir := filepath.Join(usb, "rtk-apps", id)
	_ = os.MkdirAll(filepath.Join(dir, "opt/bin"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "opt/bin", id), []byte("bin"), 0o755)
	_ = os.Remove(filepath.Join(root, "opt/bin", id))
	_ = os.Symlink(filepath.Join(dir, "opt/bin", id), filepath.Join(root, "opt/bin", id))
	m := Manifest{ID: id, USBDir: dir}
	if err := saveManifest(root, m); err != nil {
		t.Fatal(err)
	}
	return dir
}

func isLinkTo(t *testing.T, p, prefix string) bool {
	st, err := os.Lstat(p)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		return false
	}
	tgt, _ := os.Readlink(p)
	return len(tgt) >= len(prefix) && tgt[:len(prefix)] == prefix
}

func TestRunningOpkgAttribution(t *testing.T) {
	fakeProc(t, map[string][3]string{
		"100": {"1", "/usb/rtk-apps/awg-manager/opt/bin/awg-manager", "awg-manager"},
		"101": {"100", "/opt/bin/opkg", "opkg|install|ttyd"},
		"200": {"1", "/opt/bin/dropbear", "dropbear"},
		"201": {"200", "/bin/sh", "-sh"},
		"202": {"201", "/opt/bin/opkg", "opkg|install|ttyd"},
		"300": {"1", "/opt/bin/rtk", "rtk"},
		"301": {"300", "/opt/bin/opkg", "opkg|install|awg-manager"},
		// самообновление AWG Manager: демон уже остановлен, скрипт осиротел
		"400": {"1", "/bin/sh", "sh|-c|opkg update; opkg install \"$ipk\"; awg-manager version"},
		"401": {"400", "/opt/bin/opkg", "opkg|install|/tmp/awg.ipk"},
	})
	apps := RunningOpkgApps()
	if !apps["awg-manager"] || len(apps) != 1 {
		t.Fatalf("ожидался только awg-manager, получено %v", apps)
	}
	if got := chainApp(202); got != "" {
		t.Fatalf("ручной opkg приписан %q", got)
	}
	if got := chainApp(301); got != "" {
		t.Fatalf("opkg, запущенный rtk, приписан %q", got)
	}
	if got := chainApp(401); got != "awg-manager" {
		t.Fatalf("скрипт самообновления: %q", got)
	}
}

func TestLaterPackagesMoveAndSharedLibStays(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"awg-manager", "", []string{"opt/bin/awg-manager"}},
		{"ttyd", "libc, libfoo, libshared", []string{"opt/bin/ttyd"}},
		{"libfoo", "libc", []string{"opt/lib/libfoo.so.1"}},
		{"libshared", "libc", []string{"opt/lib/libshared.so.1"}},
		{"curl", "libshared", []string{"opt/bin/curl"}},
		{"libc", "", nil},
	})
	dir := usbApp(t, root, "awg-manager")
	fakeProc(t, nil)
	HandlePkgChanges(root, []string{"ttyd", "libfoo", "libshared"}, nil, map[string]bool{"awg-manager": true}, nil)
	if !isLinkTo(t, filepath.Join(root, "opt/bin/ttyd"), dir) {
		t.Fatal("ttyd не перенесён")
	}
	if !isLinkTo(t, filepath.Join(root, "opt/lib/libfoo.so.1"), dir) {
		t.Fatal("libfoo (нужна только ttyd) не перенесена")
	}
	if isLinkTo(t, filepath.Join(root, "opt/lib/libshared.so.1"), dir) {
		t.Fatal("общая библиотека, нужная curl, не должна переноситься")
	}
	m, _ := LoadManifest(root, "awg-manager")
	if !inSet(m.LaterPkgs, "ttyd") || !inSet(m.LaterPkgs, "libfoo") || inSet(m.LaterPkgs, "libshared") {
		t.Fatalf("манифест: %v", m.LaterPkgs)
	}

	// обновление пакета: opkg положил новый файл во встроенную память
	p := filepath.Join(root, "opt/bin/ttyd")
	_ = os.Remove(p)
	_ = os.WriteFile(p, []byte("new"), 0o755)
	HandlePkgChanges(root, []string{"ttyd"}, nil, nil, nil)
	if !isLinkTo(t, p, dir) {
		t.Fatal("после обновления ttyd не перенесён снова")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "opt/bin/ttyd")); string(b) != "new" {
		t.Fatalf("на USB старая копия: %q", b)
	}
}

func TestManualInstallNotMoved(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"awg-manager", "", []string{"opt/bin/awg-manager"}},
		{"ttyd", "libc", []string{"opt/bin/ttyd"}},
	})
	usbApp(t, root, "awg-manager")
	fakeProc(t, nil)
	HandlePkgChanges(root, []string{"ttyd"}, nil, map[string]bool{}, nil)
	st, _ := os.Lstat(filepath.Join(root, "opt/bin/ttyd"))
	if st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("пакет, поставленный вручную, перенесён")
	}
}

func TestExistingCandidatesByProcess(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"awg-manager", "", []string{"opt/bin/awg-manager"}},
		{"ttyd", "libc, libfoo", []string{"opt/bin/ttyd"}},
		{"libfoo", "libc", []string{"opt/lib/libfoo.so.1"}},
		{"nano", "", []string{"opt/bin/nano"}},
	})
	usbApp(t, root, "awg-manager")
	fakeProc(t, map[string][3]string{
		"100": {"1", filepath.Join(root, "usb/rtk-apps/awg-manager/opt/bin/awg-manager"), "awg-manager"},
		"101": {"100", filepath.Join(root, "opt/bin/ttyd"), "ttyd"},
		"102": {"1", filepath.Join(root, "opt/bin/nano"), "nano"},
	})
	c := ExistingLaterCandidates(root, mustApp(t, "awg-manager"))
	var names []string
	for _, x := range c {
		names = append(names, x.Pkg)
	}
	if len(names) != 2 || names[0] != "libfoo" || names[1] != "ttyd" {
		t.Fatalf("кандидаты: %v", names)
	}
}

func mustApp(t *testing.T, id string) App {
	a, ok := Find(id)
	if !ok {
		t.Fatal(id)
	}
	return a
}

func TestRemoveLaterKeepsNeeded(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"ttyd", "libfoo", []string{"opt/bin/ttyd"}},
		{"libfoo", "", []string{"opt/lib/libfoo.so.1"}},
		{"other", "libfoo", nil},
	})
	_ = saveManifest(root, Manifest{ID: "awg-manager", LaterPkgs: []string{"ttyd", "libfoo"}})
	// opkg на машине тестов может отсутствовать: проверяем решение, а не удаление.
	st := readStatus(root)
	users := st.reverseUsers("libfoo")
	if len(users) != 2 {
		t.Fatalf("reverseUsers: %v", users)
	}
}
