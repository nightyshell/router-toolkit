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

func TestCatalogCompleteness(t *testing.T) {
	want := []string{"z2k", "nfqws2", "awg-manager", "firc", "magitrickle", "sing-box"}
	for _, id := range want {
		if _, ok := Find(id); !ok {
			t.Errorf("missing app %q in catalog", id)
		}
	}
}

func TestCheckSpaceAndRAM(t *testing.T) {
	sb, _ := Find("sing-box")
	// 128 MB RAM fails for sing-box (MinRAM 256)
	r := Check(sb, 100<<20, 0, 128)
	if r.OK || len(r.Errors) == 0 {
		t.Fatalf("expected RAM error on 128MB: %+v", r)
	}
	// 256 MB RAM, low /opt, USB available → UseUSB
	r = Check(sb, 5<<20, 500<<20, 256)
	if !r.OK || !r.UseUSB {
		t.Fatalf("expected USB placement: %+v", r)
	}
	// Low /opt and no USB → error
	r = Check(sb, 5<<20, 0, 256)
	if r.OK {
		t.Fatalf("expected space error: %+v", r)
	}
	// Lightweight firc on 128 MB RAM with plenty of /opt
	firc, _ := Find("firc")
	r = Check(firc, 50<<20, 0, 128)
	if !r.OK || r.UseUSB {
		t.Fatalf("firc should fit on /opt: %+v", r)
	}
}

func TestEnsureRepoAndArch(t *testing.T) {
	arch := EntwareRepoArch("arch all 1\narch mipsel-3.4_kn 10\n", "mipsle")
	if arch != "mipsel-k3.4" {
		t.Fatalf("arch=%q", arch)
	}
	root := t.TempDir()
	awg, _ := Find("awg-manager")
	p, err := EnsureRepo(root, awg, "aarch64-k3.10")
	if err != nil || p == "" {
		t.Fatalf("EnsureRepo: %v %q", err, p)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "http://repo.hoaxisr.ru/aarch64-k3.10") {
		t.Fatalf("repo conf: %s", b)
	}
	// Idempotent for firc (same hoaxisr repo)
	firc, _ := Find("firc")
	p2, err := EnsureRepo(root, firc, "aarch64-k3.10")
	if err != nil || p2 != p {
		t.Fatalf("expected dedup repo: %q vs %q, err=%v", p2, p, err)
	}
}

func TestRelocateToUSBAndMountHook(t *testing.T) {
	root := t.TempDir()
	usb := t.TempDir()
	srcDir := filepath.Join(root, "opt/etc/firc")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, "cfg.yaml"), []byte("ok: true\n"), 0o600)

	moved, err := RelocateToUSB(root, usb, "firc", []string{"opt/etc/firc", "opt/bin/missing"})
	if err != nil || moved != 1 {
		t.Fatalf("moved=%d err=%v", moved, err)
	}
	st, err := os.Lstat(srcDir)
	if err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s", srcDir)
	}
	got, err := os.ReadFile(filepath.Join(srcDir, "cfg.yaml"))
	if err != nil || string(got) != "ok: true\n" {
		t.Fatalf("symlink read: %q %v", got, err)
	}
	// Second run is idempotent
	moved2, err := RelocateToUSB(root, usb, "firc", []string{"opt/etc/firc"})
	if err != nil || moved2 != 0 {
		t.Fatalf("expected 0 on second run: %d %v", moved2, err)
	}

	if err := InstallMountHook(root, usb, []string{"firc"}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"opt/etc/init.d/S05rtk-wait-usb", "opt/etc/ndm/fs.d/050-rtk-usb-apps.sh"} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || !strings.Contains(string(b), usb) {
			t.Fatalf("%s: %v %s", rel, err, b)
		}
	}
}

func TestInstallUpdateUninstallMocked(t *testing.T) {
	old := RunOp
	var cmds []string
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { RunOp = old })

	root := t.TempDir()
	usb := t.TempDir()
	nfq, _ := Find("nfqws2")
	var buf bytes.Buffer
	if err := Install(context.Background(), root, nfq, usb, "aarch64-k3.10", &buf); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmds, " | ")
	if !strings.Contains(joined, "opkg update") || !strings.Contains(joined, "opkg -t "+OpkgTmp+" install nfqws2-keenetic") {
		t.Fatalf("install cmds: %s", joined)
	}
	cmds = nil
	if err := Update(context.Background(), root, nfq, usb, "aarch64-k3.10", &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(cmds, " | "), "opkg -t "+OpkgTmp+" upgrade nfqws2-keenetic") {
		t.Fatalf("update cmds: %v", cmds)
	}
	cmds = nil
	if err := Uninstall(context.Background(), root, nfq, usb, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(cmds, " | "), "opkg remove nfqws2-keenetic") {
		t.Fatalf("uninstall cmds: %v", cmds)
	}
}
