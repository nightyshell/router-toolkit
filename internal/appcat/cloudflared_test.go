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

func TestInstallCloudflaredUSB(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	oldT := OpkgTmp
	OpkgTmp = filepath.Join(t.TempDir(), "opkg-tmp")
	defer func() { OpkgTmp = oldT }()
	var cmds []string
	old := RunOp
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		j := name + " " + strings.Join(args, " ")
		cmds = append(cmds, j)
		if strings.Contains(j, "opkg download cloudflared") { // имитация распаковки
			p := filepath.Join(usb, "rtk-apps/cloudflared/opt/bin/cloudflared")
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte("bin"), 0o755)
		}
		return nil
	}
	defer func() { RunOp = old }()
	if err := InstallCloudflared(context.Background(), root, usb, io.Discard); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(cmds, "|")
	if strings.Contains(all, "opkg install") || strings.Contains(all, "opkg -t") {
		t.Fatal("на USB-пути opkg install не нужен:", all)
	}
	if !strings.Contains(all, "mount -o remount,exec "+usb) {
		t.Fatal("нет remount,exec:", all)
	}
	tgt, err := os.Readlink(filepath.Join(root, CloudflaredLink))
	if err != nil || !strings.HasPrefix(tgt, usb) {
		t.Fatal(tgt, err)
	}
	if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d/S05rtk-wait-usb")); err != nil {
		t.Fatal("нет хука ожидания USB")
	}
	if err := RemoveCloudflared(context.Background(), root, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, CloudflaredLink)); err == nil {
		t.Fatal("ссылка осталась")
	}
	if _, err := os.Stat(filepath.Join(usb, "rtk-apps/cloudflared")); err == nil {
		t.Fatal("копия на USB осталась")
	}
}

func TestInstallCloudflaredInternal(t *testing.T) {
	var cmds []string
	old := RunOp
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		return nil
	}
	defer func() { RunOp = old }()
	if err := InstallCloudflared(context.Background(), t.TempDir(), "", io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 1 || cmds[0] != "opkg -t "+OpkgTmp+" install cloudflared" {
		t.Fatal(cmds)
	}
}
