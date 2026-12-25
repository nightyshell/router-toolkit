package appcat

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func z2kRootFixture(t *testing.T, panel bool) string {
	t.Helper()
	root := t.TempDir()
	init := filepath.Join(root, "opt/etc/init.d")
	os.MkdirAll(init, 0o755)
	for _, s := range []string{"S51z2k-warp", "S96z2k-rt-proxy", "S98tg-tunnel", "S99zapret2", "S99z2k-scheduler", "S51dropbear", "S99rtk"} {
		os.WriteFile(filepath.Join(init, s), []byte("#!/bin/sh\n"), 0o755)
	}
	os.MkdirAll(filepath.Join(root, "opt/zapret2/lib"), 0o755)
	for _, f := range []string{"lib/webpanel.sh", "lib/utils.sh", "lib/auto_update.sh", "z2k.sh", ".z2k-installed-tag"} {
		os.WriteFile(filepath.Join(root, "opt/zapret2", f), nil, 0o644)
	}
	os.WriteFile(filepath.Join(root, "opt/zapret2/z2k-geosite.sh"), nil, 0o755)
	if panel {
		os.WriteFile(filepath.Join(init, "S96z2k-webpanel"), []byte("#!/bin/sh\n"), 0o755)
		os.MkdirAll(filepath.Join(root, "opt/zapret2/webpanel"), 0o755)
	}
	return root
}

func fakeRun(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	old := RunOp
	RunOp = func(_ context.Context, _ time.Duration, out io.Writer, name string, args ...string) error {
		calls = append(calls, filepath.Base(name)+" "+strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { RunOp = old })
	return &calls
}

func TestZ2KPanelConfig(t *testing.T) {
	root := z2kRootFixture(t, false)
	p := ReadZ2KPanel(root)
	if p.Installed || p.Port != 8088 || p.Auth || p.URL("10.0.0.1") != "http://10.0.0.1:8088/" || !strings.Contains(p.Access(), "без пароля") {
		t.Fatalf("%+v", p)
	}
	root = z2kRootFixture(t, true)
	os.WriteFile(filepath.Join(root, "opt/zapret2/webpanel/port"), []byte("9090\n"), 0o644)
	os.WriteFile(filepath.Join(root, "opt/zapret2/webpanel/bind"), []byte("10.1.2.3\n"), 0o644)
	os.WriteFile(filepath.Join(root, "opt/zapret2/config"), []byte("X=1\nZ2K_PANEL_AUTH=\"1\"\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "var/run"), 0o755)
	os.WriteFile(filepath.Join(root, "var/run/z2k-webpanel.pid"), []byte("4242\n"), 0o644)
	old := pidAlive
	pidAlive = func(pid int) bool { return pid == 4242 }
	defer func() { pidAlive = old }()
	p = ReadZ2KPanel(root)
	if !p.Installed || !p.Running || p.Port != 9090 || !p.Auth || p.URL("10.0.0.1") != "http://10.1.2.3:9090/" || !strings.Contains(p.Access(), "веб-интерфейса роутера") {
		t.Fatalf("%+v", p)
	}
	os.WriteFile(filepath.Join(root, "opt/zapret2/webpanel/bind"), []byte("0.0.0.0"), 0o644)
	if ReadZ2KPanel(root).URL("10.0.0.1") != "http://10.0.0.1:9090/" {
		t.Fatal("0.0.0.0 → адрес роутера")
	}
}

func TestZ2KServices(t *testing.T) {
	old := ProcCmdlines
	ProcCmdlines = func() []string {
		return []string{"/opt/zapret2/nfq2/nfqws2 --user=nobody", "/opt/bin/sh /opt/zapret2/z2k-scheduler.sh"}
	}
	defer func() { ProcCmdlines = old }()
	got := map[string]bool{}
	for _, s := range Z2KServices("/") {
		got[s.Name] = s.Running
	}
	if !got["nfqws2"] || !got["z2k-scheduler"] || got["z2k-rt-proxy"] || got["tg-tunnel"] {
		t.Fatal(got)
	}
}

func TestZ2KRestartAndGeosite(t *testing.T) {
	root := z2kRootFixture(t, false)
	calls := fakeRun(t)
	var out bytes.Buffer
	if err := Z2KRestart(context.Background(), root, &out); err != nil {
		t.Fatal(err)
	}
	j := strings.Join(*calls, "|")
	if j != "S99z2k-scheduler stop|S99zapret2 stop|S98tg-tunnel stop|S96z2k-rt-proxy stop|S51z2k-warp stop|S51z2k-warp start|S96z2k-rt-proxy start|S98tg-tunnel start|S99zapret2 start|S99z2k-scheduler start" {
		t.Fatal(j)
	}
	if strings.Contains(j, "dropbear") || strings.Contains(j, "rtk") {
		t.Fatal("тронуты dropbear/rtk")
	}
	*calls = nil
	if err := Z2KGeosite(context.Background(), root, &out); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || !strings.HasSuffix((*calls)[0], "z2k-geosite.sh fetch") || (*calls)[1] != "S99zapret2 restart" {
		t.Fatal(*calls)
	}
}

func TestZ2KPanelInstallRemove(t *testing.T) {
	root := z2kRootFixture(t, false)
	work := t.TempDir()
	oldW, oldF := z2kWorkPanel, Z2KFreeOpt
	z2kWorkPanel = work
	defer func() { z2kWorkPanel, Z2KFreeOpt = oldW, oldF }()
	calls := fakeRun(t)
	var out bytes.Buffer
	Z2KFreeOpt = func(string) uint64 { return 1 << 20 }
	if err := Z2KPanelInstall(context.Background(), root, &out); err == nil || !strings.Contains(err.Error(), "мало места") || len(*calls) != 0 {
		t.Fatal(err, *calls)
	}
	Z2KFreeOpt = func(string) uint64 { return 15 << 20 }
	if err := Z2KPanelInstall(context.Background(), root, &out); err == nil || !strings.Contains(err.Error(), "install.sh") {
		t.Fatal("без install.sh после загрузки — ошибка, установщик не запускается", err, *calls)
	}
	*calls = nil
	os.WriteFile(filepath.Join(work, "install.sh"), nil, 0o644)
	if err := Z2KPanelInstall(context.Background(), root, &out); err == nil || !strings.Contains(err.Error(), "S96z2k-webpanel") {
		t.Fatal("без службы после установщика — ошибка", err)
	}
	if len(*calls) != 2 || !strings.Contains((*calls)[0], "webpanel_refresh_source") || !strings.Contains((*calls)[0], "_z2k_manifest_sha") || (*calls)[1] != "sh "+work+"/install.sh" {
		t.Fatal(*calls)
	}
	// установлено → перезапуск и удаление через uninstall.sh
	root = z2kRootFixture(t, true)
	*calls = nil
	if err := Z2KPanelRestart(context.Background(), root, &out); err != nil || (*calls)[0] != "S96z2k-webpanel restart" {
		t.Fatal(err, *calls)
	}
	os.WriteFile(filepath.Join(work, "uninstall.sh"), nil, 0o644)
	*calls = nil
	if err := Z2KPanelRemove(context.Background(), root, &out); err != nil || len(*calls) != 1 || (*calls)[0] != "sh "+work+"/uninstall.sh" {
		t.Fatal(err, *calls)
	}
	// исходников нет и скачать не вышло — остановка службы и удаление файлов панели
	os.Remove(filepath.Join(work, "uninstall.sh"))
	*calls = nil
	if err := Z2KPanelRemove(context.Background(), root, &out); err != nil || ReadZ2KPanel(root).Installed {
		t.Fatal(err, *calls)
	}
}

func TestInstallZ2KAutoPanel(t *testing.T) {
	root := z2kRootFixture(t, false)
	os.MkdirAll(filepath.Join(root, "opt/etc/opkg"), 0o755)
	oldW, oldF := z2kWorkPanel, Z2KFreeOpt
	z2kWorkPanel = t.TempDir()
	os.WriteFile(filepath.Join(z2kWorkPanel, "install.sh"), nil, 0o644)
	defer func() { z2kWorkPanel, Z2KFreeOpt = oldW, oldF }()
	a, _ := Find("z2k")
	for _, free := range []uint64{1 << 20, 15 << 20} {
		Z2KFreeOpt = func(string) uint64 { return free }
		calls := fakeRun(t)
		var out bytes.Buffer
		if err := Install(context.Background(), root, a, "", "aarch64-k3.10", &out); err != nil {
			t.Fatal("сбой панели не должен ронять установку z2k:", err)
		}
		j := strings.Join(*calls, "|")
		if !strings.Contains(out.String(), "⚠️ z2k установлен, но веб-панель не установлена") {
			t.Fatal(out.String())
		}
		if (free > Z2KPanelMinFree) != strings.Contains(j, "webpanel_refresh_source") {
			t.Fatal(free, j)
		}
	}
}

func TestZ2KNeedsFiles(t *testing.T) {
	root := z2kRootFixture(t, false)
	os.Remove(filepath.Join(root, "opt/zapret2/lib/utils.sh"))
	calls := fakeRun(t)
	old := Z2KFreeOpt
	Z2KFreeOpt = func(string) uint64 { return 15 << 20 }
	defer func() { Z2KFreeOpt = old }()
	if err := Z2KPanelInstall(context.Background(), root, io.Discard); err == nil || !strings.Contains(err.Error(), "lib/utils.sh") || len(*calls) != 0 {
		t.Fatal(err, *calls)
	}
	os.Remove(filepath.Join(root, "opt/zapret2/z2k-geosite.sh"))
	if err := Z2KGeosite(context.Background(), root, io.Discard); err == nil || len(*calls) != 0 {
		t.Fatal(err, *calls)
	}
}

// Настоящий запуск сгенерированной команды в /bin/sh — и напрямую, и через обёртку, которая, как /bin/sh
// на Keenetic, отбрасывает всё после «-c скрипт».
func TestZ2KPanelFetchRealShell(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("нет /bin/sh")
	}
	root := t.TempDir()
	zd := filepath.Join(root, "opt/zapret2 dir'q") // пробел и кавычка — проверка экранирования
	os.MkdirAll(filepath.Join(zd, "lib"), 0o755)
	log := filepath.Join(root, "log")
	os.WriteFile(filepath.Join(zd, "lib/utils.sh"), []byte("echo \"utils $ZAPRET2_DIR\" >> \"$LOG\"\n"), 0o644)
	os.WriteFile(filepath.Join(zd, "lib/auto_update.sh"), []byte("echo auto >> \"$LOG\"\n"), 0o644)
	os.WriteFile(filepath.Join(zd, "lib/webpanel.sh"), []byte("webpanel_refresh_source() { echo \"refresh $1 $(_z2k_manifest_sha x) $WORK_DIR\" >> \"$LOG\"; touch \"$1/install.sh\"; }\n"), 0o644)
	os.WriteFile(filepath.Join(zd, "z2k.sh"), []byte("#!/bin/sh\nfoo=1\n_z2k_manifest_sha() {\n    echo SHA-$1\n}\nbar=2\n"), 0o644)
	oldW := z2kWorkPanel
	z2kWorkPanel = filepath.Join(root, "work panel")
	defer func() { z2kWorkPanel = oldW }()
	// z2kDir относителен root: подменяем root так, чтобы filepath.Join(root, z2kDir) == zd
	base := filepath.Join(root, "r")
	os.MkdirAll(filepath.Join(base, "opt"), 0o755)
	os.Symlink(zd, filepath.Join(base, "opt/zapret2"))
	a := z2kPanelFetch(base)
	want := "utils " + filepath.Join(base, "opt/zapret2") + "\nauto\nrefresh " + z2kWorkPanel + " SHA-x /tmp/z2k\n"
	wrap := filepath.Join(root, "keenetic-sh")
	os.WriteFile(wrap, []byte("#!/bin/sh\n# как /bin/sh Keenetic: аргументы после скрипта теряются\nexec /bin/sh -c \"$2\"\n"), 0o755)
	for _, sh := range []string{"/bin/sh", wrap} {
		os.Remove(log)
		os.RemoveAll(z2kWorkPanel)
		cmd := exec.Command(sh, a[1:]...)
		cmd.Env = append(os.Environ(), "LOG="+log, "ZAPRET2_DIR=")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", sh, err, b)
		}
		got, _ := os.ReadFile(log)
		if string(got) != want {
			t.Fatalf("%s:\n%q\nwant\n%q", sh, got, want)
		}
		if _, err := os.Stat(filepath.Join(z2kWorkPanel, "install.sh")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStripANSI(t *testing.T) {
	in := "\x1b[1;37m Checking lighttpd... \x1b[m\x1b[1;31m dead. \x1b[m [1;32mok[m [1] x\x1b[K"
	if got := StripANSI(in); got != " Checking lighttpd...  dead.  ok [1] x" {
		t.Fatalf("%q", got)
	}
	var out bytes.Buffer
	tl := newTailer("", &out, nil)
	tl.feed([]byte("\x1b[1;31mfail\x1b[0m\n"))
	if out.String() != "fail\n" {
		t.Fatalf("%q", out.String())
	}
}

func TestOpkgUsesRAMTmp(t *testing.T) {
	old := OpkgTmp
	OpkgTmp = filepath.Join(t.TempDir(), "opkg-tmp")
	defer func() { OpkgTmp = old }()
	var seen []string
	var existed bool
	oldR := RunOp
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		seen = append([]string{name}, args...)
		_, err := os.Stat(OpkgTmp)
		existed = err == nil
		return nil
	}
	defer func() { RunOp = oldR }()
	if err := opkgRAM(context.Background(), time.Second, io.Discard, "install", "lighttpd"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, " ") != "opkg -t "+OpkgTmp+" install lighttpd" || !existed {
		t.Fatal(seen, existed)
	}
	if _, err := os.Stat(OpkgTmp); err == nil {
		t.Fatal("каталог не убран")
	}
}

func TestZ2KPanelSetAuthRealShell(t *testing.T) {
	root := z2kRootFixture(t, true)
	// заглушка set_flag в том же виде, что у z2k: правит/добавляет KEY=VAL
	os.WriteFile(filepath.Join(root, "opt/zapret2/lib/utils.sh"), []byte(`set_flag() { k="$1"; v="$2"; f="$3"; [ -f "$f" ] || return 1
if grep -q "^$k=" "$f"; then sed -i "s/^$k=.*/$k=$v/" "$f"; else echo "$k=$v" >> "$f"; fi; }
`), 0o644)
	os.WriteFile(filepath.Join(root, "opt/zapret2/config"), []byte("ENABLED=1\n"), 0o644)
	for _, on := range []bool{true, false, true} {
		if err := Z2KPanelSetAuth(context.Background(), root, on, io.Discard); err != nil {
			t.Fatal(on, err)
		}
		if ReadZ2KPanel(root).Auth != on {
			t.Fatal("флаг не тот", on)
		}
	}
	b, _ := os.ReadFile(filepath.Join(root, "opt/zapret2/config"))
	if strings.Count(string(b), "Z2K_PANEL_AUTH=") != 1 || !strings.Contains(string(b), "ENABLED=1") {
		t.Fatalf("%q", b)
	}
}

func TestZ2KNfqws2Conflict(t *testing.T) {
	root := t.TempDir()
	z, _ := Find("z2k")
	n, _ := Find("nfqws2")
	if ConflictInstalled(root, n) != "" || ConflictInstalled(root, z) != "" {
		t.Fatal("ничего не установлено — конфликта нет")
	}
	// z2k со своим nfqws2 внутри opt/zapret2 — отдельный nfqws2 не считается установленным
	os.MkdirAll(filepath.Join(root, "opt/zapret2/nfq2"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/zapret2/nfq2/nfqws2"), nil, 0o755)
	if Installed(root, n) {
		t.Fatal("nfqws2 из z2k принят за отдельный nfqws2")
	}
	if c := ConflictInstalled(root, n); c != z.Name {
		t.Fatal(c)
	}
	calls := fakeRun(t)
	if err := Install(context.Background(), root, n, "", "aarch64-k3.10", io.Discard); err == nil || !strings.Contains(err.Error(), "конфликтует") || len(*calls) != 0 {
		t.Fatal("установка nfqws2 при z2k должна отказать до любых команд", err, *calls)
	}
	root2 := t.TempDir()
	os.MkdirAll(filepath.Join(root2, "opt/usr/bin"), 0o755)
	os.WriteFile(filepath.Join(root2, "opt/usr/bin/nfqws2"), nil, 0o755)
	if err := Install(context.Background(), root2, z, "", "aarch64-k3.10", io.Discard); err == nil || !strings.Contains(err.Error(), "nfqws2") {
		t.Fatal("и наоборот", err)
	}
}
