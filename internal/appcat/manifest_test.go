package appcat

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, p string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func status(root string, pkgs ...string) {
	var b strings.Builder
	for _, p := range pkgs {
		b.WriteString("Package: " + p + "\nStatus: install user installed\n\n")
	}
	touch2(filepath.Join(root, "opt/lib/opkg/status"), b.String())
}

func touch2(p, s string) { os.MkdirAll(filepath.Dir(p), 0o755); os.WriteFile(p, []byte(s), 0o644) }

func TestManifestDiff(t *testing.T) {
	root := t.TempDir()
	a, _ := Find("nfqws2")
	touch(t, filepath.Join(root, "opt/etc/init.d/S51dropbear"))
	touch2(filepath.Join(root, "opt/etc/opkg/entware.conf"), "x")
	status(root, "busybox", "dropbear")
	before := takeSnap(root, a)
	touch(t, filepath.Join(root, "opt/etc/init.d/S99nfqws2"))
	touch(t, filepath.Join(root, "opt/etc/init.d/S99rtk"))
	touch2(filepath.Join(root, "opt/etc/opkg/nfqws2.conf"), "x")
	status(root, "busybox", "dropbear", "nfqws2-keenetic", "curl", "libc")
	usb := t.TempDir()
	os.MkdirAll(filepath.Join(usb, "rtk-apps/nfqws2/opt/usr/share/nfqws2"), 0o755)
	os.MkdirAll(filepath.Join(root, "opt/usr/share"), 0o755)
	os.Symlink(filepath.Join(usb, "rtk-apps/nfqws2/opt/usr/share/nfqws2"), filepath.Join(root, "opt/usr/share/nfqws2"))
	recordManifest(root, a, before, usb, false)
	m, ok := LoadManifest(root, "nfqws2")
	if !ok {
		t.Fatal("нет манифеста")
	}
	if strings.Join(m.Inits, ",") != "S99nfqws2" || strings.Join(m.Repos, ",") != "nfqws2.conf" ||
		strings.Join(m.Pkgs, ",") != "nfqws2-keenetic" || len(m.Links) != 1 || m.USBDir != filepath.Join(usb, "rtk-apps/nfqws2") {
		t.Fatalf("%+v", m)
	}
}

func TestManifestPanelMergeAndRemove(t *testing.T) {
	root := t.TempDir()
	z, _ := Find("z2k")
	before := takeSnap(root, z)
	touch(t, filepath.Join(root, "opt/etc/init.d/S99zapret2"))
	status(root, "zapret2")
	recordManifest(root, z, before, "", false)
	before = takeSnap(root, z)
	touch(t, filepath.Join(root, "opt/etc/init.d/S96z2k-webpanel"))
	status(root, "zapret2", "lighttpd", "lighttpd-mod-cgi")
	recordManifest(root, z, before, "", true)
	m, _ := LoadManifest(root, "z2k")
	if strings.Join(m.Inits, ",") != "S96z2k-webpanel,S99zapret2" || strings.Join(m.Panel, ",") != "S96z2k-webpanel" ||
		strings.Join(m.PanelPkg, ",") != "lighttpd,lighttpd-mod-cgi" {
		t.Fatalf("%+v", m)
	}
	forgetPanel(root)
	m, _ = LoadManifest(root, "z2k")
	if strings.Join(m.Inits, ",") != "S99zapret2" || strings.Join(m.Pkgs, ",") != "zapret2" || len(m.Panel) != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestManifestSharedPackageKept(t *testing.T) {
	root := t.TempDir()
	saveManifest(root, Manifest{ID: "firc", Pkgs: []string{"lighttpd", "firc"}})
	saveManifest(root, Manifest{ID: "z2k", Pkgs: []string{"lighttpd", "zapret2"}, Inits: []string{"S99zapret2", "S99rtk"}})
	status(root, "lighttpd", "firc", "zapret2")
	touch(t, filepath.Join(root, "opt/etc/init.d/S99zapret2"))
	touch(t, filepath.Join(root, "opt/etc/init.d/S99rtk"))
	calls := fakeRun(t)
	z, _ := Find("z2k")
	m, _ := LoadManifest(root, "z2k")
	removeManifestItems(context.Background(), root, z, m, false, io.Discard)
	j := strings.Join(*calls, "|")
	if strings.Contains(j, "lighttpd") || !strings.Contains(j, "opkg remove zapret2") {
		t.Fatal(j)
	}
	if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d/S99rtk")); err != nil {
		t.Fatal("S99rtk тронут")
	}
}

func TestOrphanScriptsWithoutSymlink(t *testing.T) {
	root := t.TempDir()
	z, _ := Find("z2k")
	touch(t, filepath.Join(root, "opt/etc/init.d/S99zapret2"))
	touch(t, filepath.Join(root, "opt/etc/init.d/S96z2k-webpanel"))
	touch(t, filepath.Join(root, "opt/etc/init.d/S99rtk"))
	touch(t, filepath.Join(root, "opt/etc/init.d/S51dropbear"))
	if BrokenUSB(root, z) || !HasLeftovers(root, z) {
		t.Fatal("осиротевшие скрипты z2k не найдены")
	}
	if s := LeftoverSummary(root, z); !strings.Contains(s, "S99zapret2") || strings.Contains(s, "/") {
		t.Fatal(s)
	}
	calls := fakeRun(t)
	if err := CleanBroken(context.Background(), root, z, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"S99zapret2", "S96z2k-webpanel"} {
		if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d", n)); err == nil {
			t.Fatal("остался", n)
		}
	}
	for _, n := range []string{"S99rtk", "S51dropbear"} {
		if _, err := os.Stat(filepath.Join(root, "opt/etc/init.d", n)); err != nil {
			t.Fatal("тронут", n)
		}
	}
	if HasLeftovers(root, z) || strings.Contains(strings.Join(*calls, "|"), "dropbear") {
		t.Fatal(*calls)
	}
	// здоровое приложение чистить нельзя
	os.MkdirAll(filepath.Join(root, "opt/zapret2"), 0o755)
	if err := CleanBroken(context.Background(), root, z, io.Discard); err == nil {
		t.Fatal("здоровое приложение")
	}
}

func TestCleanBrokenUsesManifest(t *testing.T) {
	root := t.TempDir()
	a, _ := Find("firc")
	saveManifest(root, Manifest{ID: "firc", Pkgs: []string{"firc", "busybox"}, Links: []string{"opt/bin/firc"}})
	status(root, "firc", "busybox")
	os.MkdirAll(filepath.Join(root, "opt/bin"), 0o755)
	os.Symlink(filepath.Join(t.TempDir(), "gone/rtk-apps/firc/opt/bin/firc"), filepath.Join(root, "opt/bin/firc"))
	if !HasLeftovers(root, a) {
		t.Fatal()
	}
	calls := fakeRun(t)
	if err := CleanBroken(context.Background(), root, a, io.Discard); err != nil {
		t.Fatal(err)
	}
	j := strings.Join(*calls, "|")
	if !strings.Contains(j, "opkg remove firc") || strings.Contains(j, "busybox") {
		t.Fatal(j)
	}
	if _, err := os.Lstat(filepath.Join(root, "opt/bin/firc")); err == nil {
		t.Fatal("ссылка осталась")
	}
	if _, ok := LoadManifest(root, "firc"); ok {
		t.Fatal("манифест остался")
	}
}
