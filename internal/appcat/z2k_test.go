package appcat

import (
	"bytes"
	"context"
	"io"
	"os"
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
	os.WriteFile(filepath.Join(root, "opt/zapret2/lib/webpanel.sh"), nil, 0o644)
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
		if (free > Z2KPanelMinFree) != strings.Contains(j, "install.sh") {
			t.Fatal(free, j)
		}
	}
}
