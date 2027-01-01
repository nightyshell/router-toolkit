package appcat

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	base := time.Now().Add(-time.Hour)
	setListTime(t, root, "awg-manager", base)
	setListTime(t, root, "ttyd", base.Add(time.Minute))
	setListTime(t, root, "libfoo", base.Add(time.Minute))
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

func setListTime(t *testing.T, root, pkg string, at time.Time) {
	p := filepath.Join(root, "opt/lib/opkg/info", pkg+".list")
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func setMaps(t *testing.T, pid, content string) {
	if err := os.WriteFile(filepath.Join(ProcRoot, pid, "maps"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func candNames(c []LaterCandidate) []string {
	var n []string
	for _, x := range c {
		n = append(n, x.Pkg)
	}
	return n
}

// z2k: lighttpd (веб-панель) запущен скриптом z2k, но нужен lighttpd-mod-cgi — не кандидат,
// поэтому его библиотеки libnettle и libgmp тоже не предлагаются.
func TestExistingCandidatesZ2KLighttpdLibsNotOffered(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"lighttpd", "libnettle, libgmp, libpcre2, libc", []string{"opt/sbin/lighttpd"}},
		{"lighttpd-mod-cgi", "lighttpd", []string{"opt/lib/lighttpd/mod_cgi.so"}},
		{"libnettle", "libgmp, libc", []string{"opt/lib/libnettle.so.8"}},
		{"libgmp", "libc", []string{"opt/lib/libgmp.so.10"}},
		{"libpcre2", "libc", []string{"opt/lib/libpcre2-8.so.0"}},
		{"libc", "", nil},
	})
	usbApp(t, root, "z2k")
	base := time.Now().Add(-2 * time.Hour)
	mp := manifestPath(root, "z2k")
	if err := os.Chtimes(mp, base, base); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"lighttpd", "lighttpd-mod-cgi", "libnettle", "libgmp", "libpcre2"} {
		setListTime(t, root, p, base.Add(time.Hour))
	}
	fakeProc(t, map[string][3]string{
		"100": {"1", "/bin/sh", "sh|/opt/etc/init.d/S99z2k|start"},
		"101": {"100", filepath.Join(root, "opt/sbin/lighttpd"), "lighttpd|-f|/opt/etc/lighttpd/z2k.conf"},
	})
	setMaps(t, "101", "77a0 r-xp /opt/lib/libnettle.so.8\n77b0 r-xp /opt/lib/libgmp.so.10\n77c0 r-xp /opt/lib/libpcre2-8.so.0\n")
	if got := candNames(ExistingLaterCandidates(root, mustApp(t, "z2k"))); len(got) != 0 {
		t.Fatalf("z2k: лишние кандидаты %v", got)
	}

	// даже если от lighttpd никто не зависит, но он поставлен раньше z2k — не кандидат, и его библиотеки тоже
	root2 := setupRoot(t, []fakePkg{
		{"lighttpd", "libnettle, libgmp", []string{"opt/sbin/lighttpd"}},
		{"libnettle", "libgmp", []string{"opt/lib/libnettle.so.8"}},
		{"libgmp", "", []string{"opt/lib/libgmp.so.10"}},
	})
	usbApp(t, root2, "z2k")
	mp2 := manifestPath(root2, "z2k")
	_ = os.Chtimes(mp2, base, base)
	for _, p := range []string{"lighttpd", "libnettle", "libgmp"} {
		setListTime(t, root2, p, base.Add(-time.Hour))
	}
	fakeProc(t, map[string][3]string{
		"100": {"1", "/bin/sh", "sh|/opt/etc/init.d/S99z2k|start"},
		"101": {"100", filepath.Join(root2, "opt/sbin/lighttpd"), "lighttpd"},
	})
	if got := candNames(ExistingLaterCandidates(root2, mustApp(t, "z2k"))); len(got) != 0 {
		t.Fatalf("z2k: пакет, поставленный раньше приложения, предложен: %v", got)
	}
}

// AWG Manager: ttyd — потомок awg-manager, поставлен позже; его библиотеки того же времени — кандидаты,
// libcap (поставлен раньше) и общие zlib/libopenssl — нет.
func TestExistingCandidatesAWGMTtyd(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"awg-manager", "libopenssl, zlib", []string{"opt/bin/awg-manager"}},
		{"ttyd", "libwebsockets-full, libcap, libc", []string{"opt/bin/ttyd"}},
		{"libwebsockets-full", "libuv, libcap, zlib, libopenssl", []string{"opt/lib/libwebsockets.so.19"}},
		{"libuv", "libc", []string{"opt/lib/libuv.so.1"}},
		{"libjson-c", "libc", []string{"opt/lib/libjson-c.so.5"}},
		{"libubox", "libc", []string{"opt/lib/libubox.so"}},
		{"libcap", "libc", []string{"opt/lib/libcap.so.2"}},
		{"zlib", "libc", []string{"opt/lib/libz.so.1"}},
		{"libopenssl", "libc", []string{"opt/lib/libssl.so.3"}},
		{"curl", "zlib, libopenssl", []string{"opt/bin/curl"}},
		{"libc", "", nil},
	})
	// libjson-c и libubox — зависимости libwebsockets-full (отдельными строками status не задать через deps выше)
	sp := filepath.Join(root, "opt/lib/opkg/status")
	b, _ := os.ReadFile(sp)
	s := strings.Replace(string(b), "Depends: libuv, libcap, zlib, libopenssl", "Depends: libuv, libjson-c, libubox, libcap, zlib, libopenssl", 1)
	_ = os.WriteFile(sp, []byte(s), 0o644)
	usbApp(t, root, "awg-manager")
	base := time.Now().Add(-3 * time.Hour)
	setListTime(t, root, "awg-manager", base)
	setListTime(t, root, "libcap", base.Add(-time.Hour))
	setListTime(t, root, "zlib", base.Add(-2*time.Hour))
	setListTime(t, root, "libopenssl", base.Add(-2*time.Hour))
	for _, p := range []string{"ttyd", "libwebsockets-full", "libuv", "libjson-c", "libubox"} {
		setListTime(t, root, p, base.Add(time.Hour))
	}
	fakeProc(t, map[string][3]string{
		"100": {"1", filepath.Join(root, "usb/rtk-apps/awg-manager/opt/bin/awg-manager"), "awg-manager"},
		"101": {"100", filepath.Join(root, "opt/bin/ttyd"), "ttyd"},
		"102": {"1", filepath.Join(root, "opt/bin/curl"), "curl"},
	})
	setMaps(t, "101", "1 r-xp /opt/lib/libwebsockets.so.19\n2 r-xp /opt/lib/libuv.so.1\n3 r-xp /opt/lib/libjson-c.so.5\n4 r-xp /opt/lib/libubox.so\n5 r-xp /opt/lib/libcap.so.2\n")
	setMaps(t, "100", "1 r-xp /opt/lib/libssl.so.3\n2 r-xp /opt/lib/libz.so.1\n")
	got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager")))
	want := []string{"libjson-c", "libubox", "libuv", "libwebsockets-full", "ttyd"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("AWGM: кандидаты %v, ожидались %v", got, want)
	}
}

func isRegular(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
}

func captureLog(t *testing.T) *strings.Builder {
	var b strings.Builder
	old := log.Writer()
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(old) })
	return &b
}

func fircRoot(t *testing.T) string {
	return setupRoot(t, []fakePkg{
		{"awg-manager", "", []string{"opt/bin/awg-manager"}},
		{"firc", "libc, socat, cJSON, libyaml", []string{"opt/bin/tunvless", "opt/bin/fircd",
			"opt/usr/share/firc/skins/default/index.html", "opt/etc/firc/firc.conf", "opt/etc/init.d/S99firc",
			"opt/etc/ndm/netfilter.d/100-firc", "opt/etc/ndm/iflayerchanged.d/100-firc"}},
		{"socat", "libc", []string{"opt/bin/socat"}},
		{"cJSON", "libc", []string{"opt/lib/libcjson.so.1"}},
		{"libyaml", "libc", []string{"opt/lib/libyaml-0.so.2"}},
		{"libc", "", nil},
	})
}

// AWG Manager ставит «AWGM Route» (пакет firc — сам приложение каталога, но не через rtk)
// вместе с socat, cJSON и libyaml: всё записывается за AWG Manager, программы, библиотеки и
// данные уходят на USB, а настройки, init-скрипт и хуки ndm остаются во встроенной памяти.
func TestAWGMRouteFircMovedToUSB(t *testing.T) {
	root := fircRoot(t)
	dir := usbApp(t, root, "awg-manager")
	fakeProc(t, nil)
	HandlePkgChanges(root, []string{"socat", "cJSON", "libyaml", "firc"}, nil, map[string]bool{"awg-manager": true}, nil)
	for _, f := range []string{"opt/bin/tunvless", "opt/bin/fircd", "opt/usr/share/firc/skins/default/index.html",
		"opt/bin/socat", "opt/lib/libcjson.so.1", "opt/lib/libyaml-0.so.2"} {
		if !isLinkTo(t, filepath.Join(root, f), dir) {
			t.Errorf("%s не перенесён на USB", f)
		}
	}
	for _, f := range []string{"opt/etc/firc/firc.conf", "opt/etc/init.d/S99firc",
		"opt/etc/ndm/netfilter.d/100-firc", "opt/etc/ndm/iflayerchanged.d/100-firc"} {
		if !isRegular(filepath.Join(root, f)) {
			t.Errorf("%s должен остаться во встроенной памяти", f)
		}
	}
	m, _ := LoadManifest(root, "awg-manager")
	for _, p := range []string{"firc", "socat", "cJSON", "libyaml"} {
		if !inSet(m.LaterPkgs, p) {
			t.Errorf("%s не записан за AWG Manager: %v", p, m.LaterPkgs)
		}
	}
	// повторная сверка не должна снова и снова переписывать манифест из-за файлов в /opt/etc
	mp := manifestPath(root, "awg-manager")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(mp, old, old)
	ReconcileLater(root, nil)
	if fi, _ := os.Stat(mp); !fi.ModTime().Equal(old) {
		t.Fatal("ReconcileLater переписал манифест, хотя переносить нечего")
	}
}

// firc поставлен отдельно через каталог rtk (есть его манифест) — AWG Manager его не забирает,
// а в журнале есть причина.
func TestFircInstalledViaCatalogNotTaken(t *testing.T) {
	root := fircRoot(t)
	usbApp(t, root, "awg-manager")
	_ = saveManifest(root, Manifest{ID: "firc"})
	fakeProc(t, nil)
	lg := captureLog(t)
	HandlePkgChanges(root, []string{"firc"}, nil, map[string]bool{"awg-manager": true}, nil)
	if !isRegular(filepath.Join(root, "opt/bin/tunvless")) {
		t.Fatal("firc, поставленный через каталог rtk, перенесён к AWG Manager")
	}
	if !strings.Contains(lg.String(), "firc не перенесён к AWG Manager: приложение каталога, поставленное отдельно через rtk") {
		t.Fatalf("нет причины в журнале: %q", lg.String())
	}
}

// Ручная установка firc не переносится, причина пишется в журнал.
func TestManualFircNotMovedLogged(t *testing.T) {
	root := fircRoot(t)
	usbApp(t, root, "awg-manager")
	fakeProc(t, nil)
	lg := captureLog(t)
	HandlePkgChanges(root, []string{"firc", "socat"}, nil, map[string]bool{}, nil)
	if !isRegular(filepath.Join(root, "opt/bin/tunvless")) {
		t.Fatal("ручная установка перенесена")
	}
	if !strings.Contains(lg.String(), "firc не перенесён: не видно, что его поставило приложение каталога") {
		t.Fatalf("нет причины в журнале: %q", lg.String())
	}
}

// Кнопка «Перенести доустановленное на USB»: firc, которым управляет AWG Manager (есть
// /opt/etc/firc/awgm-ext.json), предлагается вместе с его зависимостями, даже если fircd
// запущен не из AWG Manager. Другое приложение каталога без такого признака не предлагается.
func TestExistingCandidatesAWGMRouteFirc(t *testing.T) {
	root := fircRoot(t)
	usbApp(t, root, "awg-manager")
	base := time.Now().Add(-2 * time.Hour)
	setListTime(t, root, "awg-manager", base)
	for _, p := range []string{"firc", "socat", "cJSON", "libyaml"} {
		setListTime(t, root, p, base.Add(time.Hour))
	}
	fakeProc(t, map[string][3]string{
		"100": {"1", filepath.Join(root, "usb/rtk-apps/awg-manager/opt/bin/awg-manager"), "awg-manager"},
		"101": {"1", filepath.Join(root, "opt/bin/fircd"), "fircd"},
	})
	if got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager"))); len(got) != 0 {
		t.Fatalf("firc без признака AWG Manager предложен: %v", got)
	}
	_ = os.WriteFile(filepath.Join(root, "opt/etc/firc/awgm-ext.json"), []byte("{}"), 0o644)
	got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager")))
	want := []string{"cJSON", "firc", "libyaml", "socat"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("кандидаты %v, ожидались %v", got, want)
	}
	// firc поставлен через каталог rtk — не предлагается
	_ = saveManifest(root, Manifest{ID: "firc"})
	if got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager"))); len(got) != 0 {
		t.Fatalf("firc из каталога rtk предложен: %v", got)
	}
}
