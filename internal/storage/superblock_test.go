package storage

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Требует mkfs.ext4 на машине разработчика; иначе тест пропускается.
func TestSuperblockFromMkfs(t *testing.T) {
	mkfs, err := exec.LookPath("mkfs.ext4")
	if err != nil {
		if _, e := os.Stat("/sbin/mkfs.ext4"); e == nil {
			mkfs = "/sbin/mkfs.ext4"
		} else {
			t.Skip("нет mkfs.ext4")
		}
	}
	img := filepath.Join(t.TempDir(), "fs.img")
	f, _ := os.Create(img)
	f.Truncate(64 << 20)
	f.Close()
	// Те же опции, что предлагает модуль для слабых флешек (как во Flashkeen).
	out, err := exec.Command(mkfs, "-q", "-F", "-b", "4096", "-m", "0", "-L", "RTKTEST",
		"-O", "^metadata_csum,^64bit,^orphan_file,^has_journal", img).CombinedOutput()
	if err != nil {
		t.Fatalf("mkfs: %v %s", err, out)
	}
	// mke2fs не принимает mount_opts — их пишет tune2fs отдельным шагом; при этом
	// tune2fs делит -E по запятым, поэтому записать можно только ОДНУ опцию.
	tune := "/sbin/tune2fs"
	if p, err := exec.LookPath("tune2fs"); err == nil {
		tune = p
	}
	if out, err := exec.Command(tune, "-E", "mount_opts=commit=60", img).CombinedOutput(); err != nil {
		t.Fatalf("tune2fs: %v %s", err, out)
	}
	sb, err := ReadSuperblock(img)
	if err != nil {
		t.Fatal(err)
	}
	if sb.Label != "RTKTEST" || sb.HasJournal() || sb.Is64bit() || sb.MetadataCsum() || sb.OrphanFile() {
		t.Fatalf("неожиданные флаги: %+v", sb)
	}
	if sb.MountOpts != "commit=60" {
		t.Fatalf("mount_opts=%q", sb.MountOpts)
	}
	if sb.Dirty() {
		t.Fatal("свежая ФС помечена как грязная")
	}
}
