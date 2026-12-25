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

func mkfile(t *testing.T, p string, size int, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), mode); err != nil {
		t.Fatal(err)
	}
}

func mockRun(t *testing.T, fn func(name string, args []string)) *[]string {
	old := RunOp
	var calls []string
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if fn != nil {
			fn(name, args)
		}
		return nil
	}
	t.Cleanup(func() { RunOp = old })
	return &calls
}

func TestRelocateRegularFilesAndDirs(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	mkfile(t, filepath.Join(root, "opt/sbin/z2k-detect"), 300<<10, 0o755)
	mkfile(t, filepath.Join(root, "opt/zapret2/nfq2/nfqws2"), 10, 0o755)
	n, err := RelocateToUSB(root, usb, "z2k", []string{"opt/zapret2", "opt/sbin/z2k-detect"})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	dst := filepath.Join(usb, "rtk-apps/z2k/opt/sbin/z2k-detect")
	st, err := os.Stat(dst)
	if err != nil || st.Mode().Perm() != 0o755 || st.Size() != 300<<10 {
		t.Fatalf("файл на USB: %v %+v", err, st)
	}
	if tgt, _ := os.Readlink(filepath.Join(root, "opt/sbin/z2k-detect")); tgt != dst {
		t.Fatal(tgt)
	}
	if _, err := os.Lstat(filepath.Join(root, "opt/sbin/z2k-detect.rtk-moving")); err == nil {
		t.Fatal("остался временный файл")
	}
	if !isLink(filepath.Join(root, "opt/zapret2")) {
		t.Fatal("каталог не перенесён")
	}
}

func TestPartialUSBMoveOffersAndMovesRest(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	fakeZ2KInstall(root)
	if _, err := RelocateToUSB(root, usb, "z2k", []string{"opt/zapret2", "opt/etc/zapret2"}); err != nil {
		t.Fatal(err)
	}
	mkfile(t, filepath.Join(root, "opt/sbin/z2k-detect"), 300<<10, 0o755)
	mkfile(t, filepath.Join(root, "opt/sbin/z2k-rt-proxy"), 200<<10, 0o755)
	z, _ := Find("z2k")
	if !NeedsMove(root, AppPaths(root, z)) {
		t.Fatal("частично на USB — кнопка «Перенести на USB» должна быть")
	}
	calls := mockRun(t, nil)
	if err := MoveToUSB(context.Background(), root, z, usb, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"z2k-detect", "z2k-rt-proxy"} {
		if !isLink(filepath.Join(root, "opt/sbin", b)) {
			t.Fatalf("%s не перенесён", b)
		}
	}
	if NeedsMove(root, AppPaths(root, z)) {
		t.Fatal("после переноса ничего не должно оставаться")
	}
	j := strings.Join(*calls, "\n")
	if !strings.Contains(j, "S99zapret2 stop") || !strings.Contains(j, "S99zapret2 start") {
		t.Fatal("службы:\n" + j)
	}
	if strings.Index(j, "stop") > strings.Index(j, "start") {
		t.Fatal("порядок stop/start")
	}
	if m, ok := LoadManifest(root, "z2k"); !ok || m.USBDir == "" {
		t.Fatal("манифест")
	}
	if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d/S05rtk-wait-usb")); err != nil {
		t.Fatal("хук")
	}
}

func TestDiscoverExtraPathsOnInstall(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	mkfile(t, filepath.Join(root, "opt/bin/rtk"), 10, 0o755)
	mkfile(t, filepath.Join(root, "opt/sbin/dropbear"), 10, 0o755)
	mkfile(t, filepath.Join(root, "opt/etc/init.d/S50old"), 10, 0o755)
	mkfile(t, filepath.Join(root, "opt/lib/opkg/info/depfoo.list"), 0, 0o644)
	nfq, _ := Find("nfqws2")
	nfq.Deps = append(nfq.Deps, "depfoo")
	mockRun(t, func(name string, args []string) {
		if strings.Contains(strings.Join(args, " "), "install") && name == "opkg" {
			mkfile(t, filepath.Join(root, "opt/mynewapp/data"), 10, 0o644)
			mkfile(t, filepath.Join(root, "opt/sbin/mynewapp-helper"), 300<<10, 0o755)
			mkfile(t, filepath.Join(root, "opt/bin/depbin"), 300<<10, 0o755)
			os.WriteFile(filepath.Join(root, "opt/lib/opkg/info/depfoo.list"), []byte("/opt/bin/depbin\n"), 0o644)
			mkfile(t, filepath.Join(root, "opt/etc/init.d/S99mynewapp"), 10, 0o755)
			mkfile(t, filepath.Join(root, "opt/bin/rtk2"), 10, 0o755) // не rtk, но обычный — допустим
			os.Symlink("/opt/bin/busybox", filepath.Join(root, "opt/bin/newlink"))
			mkfile(t, filepath.Join(root, "opt/share/mynewapp/x"), 10, 0o644)
		}
	})
	if err := Install(context.Background(), root, nfq, usb, "aarch64-k3.10", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	m, ok := LoadManifest(root, nfq.ID)
	if !ok {
		t.Fatal("нет манифеста")
	}
	got := strings.Join(m.ExtraPaths, ",")
	for _, want := range []string{"opt/mynewapp", "opt/sbin/mynewapp-helper", "opt/share/mynewapp"} {
		if !strings.Contains(got, want) {
			t.Fatalf("не найден %s: %s", want, got)
		}
	}
	for _, bad := range []string{"depbin", "init.d", "newlink", "opt/bin/rtk,", "dropbear"} {
		if strings.Contains(got+",", bad) {
			t.Fatalf("лишний %s: %s", bad, got)
		}
	}
	for _, p := range []string{"opt/mynewapp", "opt/sbin/mynewapp-helper", "opt/share/mynewapp"} {
		if !isLink(filepath.Join(root, p)) {
			t.Fatalf("%s не перенесён на USB", p)
		}
	}
	if isLink(filepath.Join(root, "opt/bin/depbin")) {
		t.Fatal("файл зависимости opkg переносить нельзя")
	}
	if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d/S99mynewapp")); err != nil {
		t.Fatal("init.d трогать нельзя")
	}

	// удаление убирает перенесённые файлы и каталоги, в т.ч. найденные
	if err := Uninstall(context.Background(), root, nfq, usb, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"opt/mynewapp", "opt/sbin/mynewapp-helper", "opt/share/mynewapp"} {
		if _, err := os.Lstat(filepath.Join(root, p)); err == nil {
			t.Fatalf("%s остался после удаления", p)
		}
	}
	if _, err := os.Stat(filepath.Join(usb, "rtk-apps", nfq.ID)); err == nil {
		t.Fatal("каталог на USB остался")
	}
}

func TestCleanBrokenRemovesRelocatedFiles(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	fakeZ2KInstall(root)
	mkfile(t, filepath.Join(root, "opt/sbin/z2k-detect"), 300<<10, 0o755)
	mockRun(t, nil)
	z, _ := Find("z2k")
	if err := MoveToUSB(context.Background(), root, z, usb, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(usb) // USB пропал
	if err := os.MkdirAll(usb, 0o755); err != nil {
		t.Fatal(err)
	}
	if !HasLeftovers(root, z) {
		t.Fatal("должны быть хвосты")
	}
	if err := CleanBroken(context.Background(), root, z, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"opt/zapret2", "opt/sbin/z2k-detect"} {
		if _, err := os.Lstat(filepath.Join(root, p)); err == nil {
			t.Fatalf("%s: битая ссылка осталась", p)
		}
	}
}
