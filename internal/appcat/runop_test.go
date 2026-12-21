package appcat

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Установщик запускает демон, который держит унаследованный stdout: RunOp не должен ждать демона.
func TestRunOpBackgroundChildDoesNotHang(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	ctx := WithReporter(context.Background(), func(s, l string) {
		mu.Lock()
		lines = append(lines, l)
		mu.Unlock()
	})
	var out bytes.Buffer
	t0 := time.Now()
	err := RunOp(ctx, 20*time.Second, &out, "/bin/sh", "-c", "echo start; (sleep 30; echo late) & echo \"\x1b[32mdone\x1b[0m\"; exit 0")
	if err != nil || time.Since(t0) > 5*time.Second {
		t.Fatalf("err=%v за %v", err, time.Since(t0))
	}
	if !strings.Contains(out.String(), "start\n") || !strings.Contains(out.String(), "done") {
		t.Fatalf("%q", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) < 2 || lines[len(lines)-1] != "done" {
		t.Fatalf("строки хода: %q", lines)
	}
}

func TestRunOpTimeoutAndExitCode(t *testing.T) {
	var out bytes.Buffer
	if err := RunOp(context.Background(), 200*time.Millisecond, &out, "/bin/sh", "-c", "sleep 5"); err == nil || !strings.Contains(err.Error(), "не завершилось") {
		t.Fatal(err)
	}
	if err := RunOp(context.Background(), 5*time.Second, &out, "/bin/sh", "-c", "exit 3"); err == nil {
		t.Fatal("код выхода потерян")
	}
}

func TestPreLinkAndFallbackRelocate(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	n, err := PreLinkToUSB(root, usb, "z2k", []string{"opt/zapret2"})
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	tgt, err := os.Readlink(filepath.Join(root, "opt/zapret2"))
	if err != nil || tgt != filepath.Join(usb, "rtk-apps/z2k/opt/zapret2") {
		t.Fatal(tgt, err)
	}
	// установщик пишет сквозь симлинк — файл оказывается на USB
	os.WriteFile(filepath.Join(root, "opt/zapret2/config"), []byte("x"), 0o644)
	if _, err := os.Stat(filepath.Join(usb, "rtk-apps/z2k/opt/zapret2/config")); err != nil {
		t.Fatal(err)
	}
	// повторно — ничего не трогает
	if n, _ := PreLinkToUSB(root, usb, "z2k", []string{"opt/zapret2"}); n != 0 {
		t.Fatal(n)
	}
	// установщик заменил симлинк настоящим каталогом — переносит RelocateToUSB
	os.Remove(filepath.Join(root, "opt/zapret2"))
	os.RemoveAll(filepath.Join(usb, "rtk-apps"))
	os.MkdirAll(filepath.Join(root, "opt/zapret2/nfq2"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/zapret2/nfq2/nfqws2"), []byte("bin"), 0o755)
	os.Symlink("nfq2/nfqws2", filepath.Join(root, "opt/zapret2/link"))
	if m, err := RelocateToUSB(root, usb, "z2k", []string{"opt/zapret2"}); err != nil || m != 1 {
		t.Fatal(m, err)
	}
	st, _ := os.Lstat(filepath.Join(root, "opt/zapret2"))
	b, _ := os.ReadFile(filepath.Join(root, "opt/zapret2/nfq2/nfqws2"))
	l, _ := os.Readlink(filepath.Join(usb, "rtk-apps/z2k/opt/zapret2/link"))
	if st.Mode()&os.ModeSymlink == 0 || string(b) != "bin" || l != "nfq2/nfqws2" {
		t.Fatal(st.Mode(), string(b), l)
	}
}

func TestBeginGuard(t *testing.T) {
	rel, err := Begin("⬇️ Установка z2k")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Begin("🔄 Обновление firc"); err == nil || !strings.Contains(err.Error(), "Установка z2k") || Busy() == "" {
		t.Fatal(err)
	}
	rel()
	rel2, err := Begin("x")
	if err != nil {
		t.Fatal(err)
	}
	rel2()
}

func TestZ2KPreLinkOnlyService(t *testing.T) {
	z, _ := Find("z2k")
	if len(z.PreLink) != 1 || z.PreLink[0] != "opt/zapret2" {
		t.Fatal(z.PreLink)
	}
	// у пакетов opkg — только собственные каталоги данных, никаких bin/etc/общих каталогов
	for _, a := range Catalog {
		for _, r := range a.PreLink {
			if a.ID != "z2k" && (!strings.Contains(r, "/share/") || !strings.HasSuffix(r, "/"+a.ID)) {
				t.Fatal(a.ID, r)
			}
		}
	}
}

// KeeneticOS монтирует USB с noexec: хуки загрузки и монтирования снимают его.
func TestMountHookRemountsExec(t *testing.T) {
	root := t.TempDir()
	if err := InstallMountHook(root, "/tmp/mnt/APPS", []string{"zapret2", "z2k"}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"opt/etc/init.d/S05rtk-wait-usb", "opt/etc/ndm/fs.d/050-rtk-usb-apps.sh"} {
		b, _ := os.ReadFile(filepath.Join(root, f))
		if !strings.Contains(string(b), `mount -o remount,exec "$REAL"`) || !strings.Contains(string(b), `cd -P "$MNT"`) {
			t.Fatalf("%s:\n%s", f, b)
		}
	}
}
