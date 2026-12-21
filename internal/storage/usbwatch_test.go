package storage

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestParseUSBMounts(t *testing.T) {
	m := ParseUSBMounts([]byte("ubi0_0 /storage ubifs rw 0 0\n/dev/sda1 /tmp/mnt/APPS ext4 rw,noexec 0 0\n/dev/sda2 /tmp/mnt/DATA vfat ro,relatime 0 0\n/dev/sdb1 /tmp/mnt/X/y ext4 rw 0 0\n"))
	if len(m) != 2 || m["APPS"] || !m["DATA"] {
		t.Fatal(m)
	}
}

func TestKmsgUSBErrLine(t *testing.T) {
	for s, want := range map[string]bool{
		"blk_update_request: I/O error, dev sda, sector 2048": true,
		"EXT4-fs error (device sda1): ext4_find_entry":        true,
		"FAT-fs (sdb1): Filesystem has been set read-only":    true,
		"sd 0:0:0:0: [sda] Attached SCSI removable disk":      false,
		"eth0: link error":                                    false,
	} {
		if KmsgUSBErrLine(s) != want {
			t.Errorf("%q", s)
		}
	}
}

type recReader struct{ recs []string }

func (r *recReader) Read(p []byte) (int, error) {
	if len(r.recs) == 0 {
		return 0, syscall.EAGAIN
	}
	n := copy(p, r.recs[0])
	r.recs = r.recs[1:]
	return n, nil
}

func TestKmsgDrain(t *testing.T) {
	var k KmsgTail
	last, n := k.drain(&recReader{[]string{"6,1,1,-;usb 1-1: new device\n", "3,2,2,-;blk_update_request: I/O error, dev sda, sector 8\n", "3,3,3,-;Buffer I/O error on dev sda1, logical block 1\n"}})
	if n != 2 || !strings.Contains(last, "Buffer I/O error") {
		t.Fatal(last, n)
	}
	if last, n := k.drain(&recReader{}); n != 0 || last != "" {
		t.Fatal("пусто")
	}
	var _ io.Reader = &recReader{}
}

func TestAppSizesDanglingNotInstalled(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt"), 0o755)
	os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(root, "opt/zapret2"))
	for _, a := range AppSizes(root, nil) {
		if a.Spec.ID == "z2k" && (a.Installed || !a.Broken) {
			t.Fatal(a)
		}
	}
}

func TestOpRecent(t *testing.T) {
	opUntil.Store(0)
	if OpRecent() {
		t.Fatal()
	}
	MarkOp()
	if !OpRecent() {
		t.Fatal()
	}
	opUntil.Store(0)
}
