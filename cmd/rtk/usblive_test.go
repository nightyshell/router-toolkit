//go:build !no_tgbot

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/usbsnap"
)

func TestUSBofAndBrokenApps(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt"), 0o755)
	os.Symlink("/tmp/mnt/uuid-a/rtk-apps/z2k/opt/zapret2", filepath.Join(root, "opt/zapret2"))
	pt, ok := usbOf(filepath.Join(root, "opt/zapret2"), []usbsnap.Part{{Mount: "/tmp/mnt/uuid-a", UUID: "uuid-a", Label: "APPS"}})
	if !ok || pt.Label != "APPS" {
		t.Fatal(pt, ok)
	}
	pt, ok = usbOf(filepath.Join(root, "opt/zapret2"), nil) // раздел не смонтирован
	if !ok || pt.UUID != "uuid-a" {
		t.Fatal(pt, ok)
	}
	os.MkdirAll(filepath.Join(root, "opt/bin"), 0o755)
	os.Symlink("/tmp/mnt/uuid-a/rtk-apps/cloudflared/opt/bin/cloudflared", filepath.Join(root, "opt/bin/cloudflared"))
	got := brokenUSBApps(root)
	if len(got) != 2 {
		t.Fatal(got)
	}
}
