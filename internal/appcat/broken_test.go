package appcat

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// usbZ2K: z2k перенесён на «флешку» usb; formatted=true — флешку отформатировали (каталог пуст).
func usbZ2K(t *testing.T, formatted bool) (root, usb string) {
	t.Helper()
	root, usb = t.TempDir(), t.TempDir()
	tgt := filepath.Join(usb, "rtk-apps/z2k/opt/zapret2")
	os.MkdirAll(tgt, 0o755)
	os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	os.Symlink(tgt, filepath.Join(root, "opt/zapret2"))
	for _, s := range []string{"S99zapret2", "S96z2k-webpanel", "S98tg-tunnel", "S51dropbear", "S99rtk"} {
		os.WriteFile(filepath.Join(root, "opt/etc/init.d", s), []byte("#!/bin/sh\n"), 0o755)
	}
	if formatted {
		os.RemoveAll(filepath.Join(usb, "rtk-apps"))
	}
	return
}

func TestBrokenUSBDetection(t *testing.T) {
	z, _ := Find("z2k")
	n, _ := Find("nfqws2")
	root, _ := usbZ2K(t, false)
	if !Installed(root, z) || BrokenUSB(root, z) {
		t.Fatal("здоровый USB-симлинк")
	}
	root, _ = usbZ2K(t, true)
	if Installed(root, z) || !BrokenUSB(root, z) || len(BrokenLinks(root, z)) != 1 {
		t.Fatal("отформатированная флешка: не установлен, сломан")
	}
	if c := ConflictInstalled(root, n); c != "" {
		t.Fatal("мёртвый z2k не должен блокировать nfqws2:", c)
	}
}

func TestCleanBroken(t *testing.T) {
	z, _ := Find("z2k")
	root, _ := usbZ2K(t, false)
	calls := fakeRun(t)
	if err := CleanBroken(context.Background(), root, z, io.Discard); err == nil || len(*calls) != 0 {
		t.Fatal("здоровое приложение чистить нельзя")
	}
	root, _ = usbZ2K(t, true)
	os.WriteFile(filepath.Join(root, "opt/keep.txt"), []byte("x"), 0o644)
	if err := CleanBroken(context.Background(), root, z, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "opt/zapret2")); err == nil {
		t.Fatal("ссылка осталась")
	}
	for _, s := range []string{"S99zapret2", "S96z2k-webpanel", "S98tg-tunnel"} {
		if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d", s)); err == nil {
			t.Fatal("осталась служба", s)
		}
	}
	for _, s := range []string{"S51dropbear", "S99rtk"} {
		if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d", s)); err != nil {
			t.Fatal("тронута чужая служба", s)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "opt/keep.txt")); err != nil {
		t.Fatal("тронут чужой файл")
	}
	if j := strings.Join(*calls, "|"); !strings.Contains(j, "S99zapret2 stop") || strings.Contains(j, "dropbear") {
		t.Fatal(j)
	}
}

func TestPreLinkReplacesDangling(t *testing.T) {
	root, _ := usbZ2K(t, true)
	newUSB := t.TempDir()
	n, err := PreLinkToUSB(root, newUSB, "z2k", []string{"opt/zapret2"})
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	tgt, _ := os.Readlink(filepath.Join(root, "opt/zapret2"))
	if !strings.HasPrefix(tgt, newUSB) {
		t.Fatal(tgt)
	}
	if _, err := os.Stat(filepath.Join(root, "opt/zapret2")); err != nil {
		t.Fatal("новая ссылка битая")
	}
}

func TestInstallRemovesDangling(t *testing.T) {
	root, _ := usbZ2K(t, true)
	n, _ := Find("nfqws2")
	os.MkdirAll(filepath.Join(root, "opt/usr/share"), 0o755)
	os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(root, "opt/usr/share/nfqws2"))
	fakeRun(t)
	if err := Install(context.Background(), root, n, "", "aarch64-k3.10", io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "opt/usr/share/nfqws2")); err == nil {
		t.Fatal("битая ссылка не убрана перед установкой")
	}
}

func TestCloudflaredDangling(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, CloudflaredLink)
	os.MkdirAll(filepath.Dir(link), 0o755)
	gone := filepath.Join(t.TempDir(), "usb/rtk-apps/cloudflared/opt/bin/cloudflared")
	os.Symlink(gone, link)
	if !dangling(link) {
		t.Fatal("ожидалась битая ссылка")
	}
	// удаление: ссылка уходит без ошибки
	if err := RemoveCloudflared(context.Background(), root, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Fatal("ссылка осталась")
	}
	// переустановка во встроенную память при битой ссылке: ссылка убирается до opkg
	os.Symlink(gone, link)
	old := RunOp
	RunOp = func(context.Context, time.Duration, io.Writer, string, ...string) error {
		if _, err := os.Lstat(link); err == nil {
			t.Error("opkg запущен поверх битой ссылки")
		}
		return nil
	}
	defer func() { RunOp = old }()
	if err := InstallCloudflared(context.Background(), root, "", io.Discard); err != nil {
		t.Fatal(err)
	}
}
