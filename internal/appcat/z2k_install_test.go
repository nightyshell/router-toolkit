package appcat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeZ2KInstall имитирует z2k.sh: если /opt/zapret2 существует (в т.ч. симлинк на пустой каталог USB),
// он уносится в .old и на его месте создаётся настоящий каталог во встроенной памяти.
func fakeZ2KInstall(root string) {
	z := filepath.Join(root, "opt/zapret2")
	if _, err := os.Lstat(z); err == nil {
		_ = os.Rename(z, z+".old.1")
		_ = os.RemoveAll(z + ".old.1")
	}
	_ = os.MkdirAll(filepath.Join(z, "nfq2"), 0o755)
	_ = os.WriteFile(filepath.Join(z, "nfq2/nfqws2"), []byte("bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "opt/etc/zapret2"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "opt/etc/init.d/S99zapret2"), []byte("#!/bin/sh\n"), 0o755)
}

func isLink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func TestZ2KInstallNonInteractiveAndUSB(t *testing.T) {
	for _, scriptErr := range []bool{false, true} {
		root, usb := t.TempDir(), t.TempDir()
		old := RunOp
		var cmds []string
		RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
			c := name + " " + strings.Join(args, " ")
			cmds = append(cmds, c)
			if strings.Contains(c, "z2k-install.sh") {
				fakeZ2KInstall(root)
				if scriptErr {
					return errors.New("exit status 1")
				}
			}
			return nil
		}
		z, _ := Find("z2k")
		var buf bytes.Buffer
		err := Install(context.Background(), root, z, usb, "aarch64-k3.10", &buf)
		RunOp = old
		if err != nil {
			t.Fatalf("scriptErr=%v: %v\n%s", scriptErr, err, buf.String())
		}
		joined := strings.Join(cmds, "\n")
		if strings.Contains(joined, "| sh") || !strings.Contains(joined, "z2k-install.sh' install </dev/null") {
			t.Fatalf("z2k должен ставиться командой install без терминала:\n%s", joined)
		}
		for _, rel := range []string{"opt/zapret2", "opt/etc/zapret2"} {
			p := filepath.Join(root, rel)
			if !isLink(p) {
				t.Fatalf("scriptErr=%v: %s не на USB\n%s", scriptErr, rel, buf.String())
			}
			if tgt, _ := os.Readlink(p); !strings.HasPrefix(tgt, filepath.Join(usb, "rtk-apps/z2k")) {
				t.Fatalf("%s → %s", rel, tgt)
			}
		}
		if _, err := os.Stat(filepath.Join(usb, "rtk-apps/z2k/opt/zapret2/nfq2/nfqws2")); err != nil {
			t.Fatal("файлы z2k не перенесены на USB", err)
		}
		m, ok := LoadManifest(root, "z2k")
		if !ok || m.USBDir == "" || len(m.Links) == 0 {
			t.Fatalf("манифест не записан: %+v %v", m, ok)
		}
		if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d/S05rtk-wait-usb")); err != nil {
			t.Fatal("хук ожидания USB не установлен")
		}
		// службы останавливались перед переносом и запускались после
		if !strings.Contains(joined, "S99zapret2 stop") || !strings.Contains(joined, "S99zapret2 start") {
			t.Fatalf("службы не остановлены/запущены вокруг переноса:\n%s", joined)
		}
	}
}

func TestZ2KInstallScriptFailureNotInstalled(t *testing.T) {
	root := t.TempDir()
	old := RunOp
	RunOp = func(_ context.Context, _ time.Duration, _ io.Writer, name string, args ...string) error {
		if strings.Contains(strings.Join(args, " "), "z2k-install.sh") {
			return errors.New("exit status 1")
		}
		return nil
	}
	defer func() { RunOp = old }()
	z, _ := Find("z2k")
	if err := Install(context.Background(), root, z, "", "aarch64-k3.10", &bytes.Buffer{}); err == nil {
		t.Fatal("сбой скрипта без установленного z2k — ошибка")
	}
}

func TestMoveToUSBAlreadyInstalled(t *testing.T) {
	root, usb := t.TempDir(), t.TempDir()
	fakeZ2KInstall(root)
	old := RunOp
	RunOp = func(context.Context, time.Duration, io.Writer, string, ...string) error { return nil }
	defer func() { RunOp = old }()
	z, _ := Find("z2k")
	if !NeedsMove(root, z.Paths) {
		t.Fatal("z2k во встроенной памяти — нужен перенос")
	}
	if err := MoveToUSB(context.Background(), root, z, usb, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if NeedsMove(root, z.Paths) || !isLink(filepath.Join(root, "opt/zapret2")) {
		t.Fatal("не перенесено")
	}
	if m, ok := LoadManifest(root, "z2k"); !ok || m.USBDir == "" {
		t.Fatal("манифест")
	}
}
