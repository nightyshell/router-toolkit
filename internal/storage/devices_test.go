package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/deps"
)

func extHead(label string, journal bool, incompat uint32) []byte {
	b := make([]byte, 4096)
	sb := b[1024:]
	binary.LittleEndian.PutUint16(sb[0x38:], 0xEF53)
	if journal {
		binary.LittleEndian.PutUint32(sb[0x5C:], compatHasJournal)
	}
	binary.LittleEndian.PutUint32(sb[0x60:], incompat)
	copy(sb[0x78:], label)
	return b
}

func TestProbeFS(t *testing.T) {
	sw := make([]byte, 4096)
	copy(sw[4086:], "SWAPSPACE2")
	copy(sw[1024+28:], "SWAP")
	ex := make([]byte, 4096)
	copy(ex[3:], "EXFAT   ")
	fat := make([]byte, 4096)
	copy(fat[82:], "FAT32   ")
	copy(fat[71:], "MYSTICK    ")
	for _, c := range []struct {
		b         []byte
		fs, label string
	}{{extHead("APPS", true, 0x2c2), "ext4", "APPS"}, {extHead("OLD", false, 0x2), "ext2", "OLD"}, {extHead("J", true, 0x2), "ext3", "J"},
		{sw, "swap", "SWAP"}, {ex, "exfat", ""}, {fat, "vfat", "MYSTICK"}, {make([]byte, 4096), "", ""}, {nil, "", ""}} {
		if fs, l := ProbeFS(c.b); fs != c.fs || l != c.label {
			t.Fatalf("%q/%q, want %q/%q", fs, l, c.fs, c.label)
		}
	}
	dir := make([]byte, 96)
	dir[0] = 0x81
	dir[32], dir[33] = 0x83, 5
	for i, r := range "SHARE" {
		binary.LittleEndian.PutUint16(dir[34+2*i:], uint16(r))
	}
	if l := ExfatLabelFromDir(dir); l != "SHARE" {
		t.Fatalf("exfat label %q", l)
	}
}

// fakeSys — /sys/block с дисками sda (Entware на sda1, swap на sda2) и sdb (две партиции).
func fakeSys(t *testing.T) {
	root := t.TempDir()
	old := sysBlock
	sysBlock = root
	t.Cleanup(func() { sysBlock = old })
	mk := func(p, v string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(v), 0o644)
	}
	mk("sda/size", "62521344")
	mk("sda/device/model", "Ultra Fit\n")
	mk("sda/device/vendor", "SanDisk \n")
	mk("sda/sda1/size", "2097152")
	mk("sda/sda2/size", "524288")
	mk("sdb/size", "15000000")
	mk("sdb/removable", "1")
	mk("sdb/sdb1/size", "8000000")
	mk("sdb/sdb2/size", "6000000")
	mk("sdb/sdb10/size", "8")
}

func fakeInv(t *testing.T) []DiskView {
	fakeSys(t)
	ms := []Mount{{Dev: "/dev/sda1", Dir: "/opt", FS: "ext4", Total: 1 << 30, Avail: 1 << 29},
		{Dev: "/dev/sdb1", Dir: "/tmp/mnt/DATA", FS: "ext4", Total: 4 << 30, Avail: 3 << 30}}
	probe := map[string][2]string{"/dev/sda1": {"ext4", "APPS"}, "/dev/sda2": {"swap", "SWAP"}, "/dev/sdb1": {"ext4", "DATA"}, "/dev/sdb2": {"exfat", "SHARE"}}
	return buildInventory(Disks(), ms, map[string]bool{"/dev/sda2": true}, "", func(d string) (string, string) { p := probe[d]; return p[0], p[1] })
}

func TestInventoryGroupsPartitions(t *testing.T) {
	inv := fakeInv(t)
	if len(inv) != 2 || inv[0].Name != "sda" || inv[1].Name != "sdb" {
		t.Fatalf("диски: %+v", inv)
	}
	a, b := inv[0], inv[1]
	if !a.HostsOpt || !a.Parts[0].IsOpt || !a.Parts[1].Swap || a.Parts[1].Use != UseSwap || a.Parts[0].Use != UseApps ||
		a.Title() != "sda · SanDisk Ultra Fit · 29.8 GiB" || a.Parts[0].Size != 1<<30 {
		t.Fatalf("sda: %+v", a)
	}
	if b.HostsOpt || !b.Removable || len(b.Parts) != 3 || b.Parts[0].Name != "sdb1" || b.Parts[1].Name != "sdb2" || b.Parts[2].Num != 10 ||
		b.Parts[0].Mount == nil || b.Parts[1].Mounted() || b.Parts[1].FS != "exfat" || b.Parts[1].Use != UseData {
		t.Fatalf("sdb: %+v", b)
	}
	// /opt по реальному устройству (симлинк) тоже защищает
	inv2 := buildInventory(Disks(), nil, nil, "/dev/sdb2", func(string) (string, string) { return "", "" })
	if !inv2[1].HostsOpt || !inv2[1].Parts[1].IsOpt {
		t.Fatal("optDev должен защищать раздел")
	}
}

type opsLog struct {
	cmds, unmounted, swapoff []string
	ensured                  []string
	deleted                  string
	busy                     bool
}

func fakeOps(t *testing.T) *opsLog {
	inv := fakeInv(t)
	l := &opsLog{}
	oi, or, oe, ou, oso, osn, osy, osl, ow, om, osm := inventory, runCmd, ensureBins, sysUnmount, sysSwapoff, sysSwapon, sysSync, sleep, writeFile, mkdirAll, sysMount
	t.Cleanup(func() {
		inventory, runCmd, ensureBins, sysUnmount, sysSwapoff, sysSwapon, sysSync, sleep, writeFile, mkdirAll, sysMount = oi, or, oe, ou, oso, osn, osy, osl, ow, om, osm
	})
	inventory = func() []DiskView {
		// после отключения разделы считаются свободными
		out := append([]DiskView(nil), inv...)
		for i := range out {
			ps := append([]PartView(nil), out[i].Parts...)
			for j := range ps {
				for _, u := range l.unmounted {
					if ps[j].Mount != nil && ps[j].Mount.Dir == u {
						ps[j].Mount = nil
					}
				}
			}
			out[i].Parts = ps
		}
		return out
	}
	runCmd = func(_ context.Context, _ io.Writer, n string, a ...string) error {
		l.cmds = append(l.cmds, n+" "+strings.Join(a, " "))
		return nil
	}
	ensureBins = func(_ context.Context, _ io.Writer, b ...string) error {
		l.ensured = append(l.ensured, b...)
		return nil
	}
	sysUnmount = func(d string) error {
		if l.busy {
			return syscall.EBUSY
		}
		l.unmounted = append(l.unmounted, d)
		return nil
	}
	sysSwapoff = func(d string) error { l.swapoff = append(l.swapoff, d); return nil }
	sysSwapon = func(string) error { return nil }
	sysSync = func() {}
	sleep = func(time.Duration) {}
	writeFile = func(p string, _ []byte, _ os.FileMode) error { l.deleted = p; return nil }
	mkdirAll = func(string, os.FileMode) error { return nil }
	sysMount = func(dev, dir, fs string) error { l.cmds = append(l.cmds, "mount "+dev+" "+dir+" "+fs); return nil }
	return l
}

func TestFormatGuards(t *testing.T) {
	l := fakeOps(t)
	var out bytes.Buffer
	ctx := context.Background()
	for _, c := range []struct{ part, f, label, want string }{
		{"/dev/sda1", FmtExt4, "APPS", "Entware"},
		{"sda2", FmtSwap, "SWAP", "Entware"}, // соседний раздел на диске с /opt
		{"sdb1", FmtExt4, "bad label!", "метка"},
		{"sdb1", "ntfs", "X", "неизвестный формат"},
		{"mtdblock3", FmtExt4, "X", "только разделы"},
		{"sdb", FmtExt4, "X", "только разделы"},
		{"sdc1", FmtExt4, "X", "не найден"},
	} {
		if err := FormatPart(ctx, c.part, c.f, c.label, &out); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c, err)
		}
	}
	if len(l.cmds) != 0 || len(l.unmounted) != 0 {
		t.Fatalf("при отказе ничего не выполняется: %+v", l)
	}
	if err := FormatPart(ctx, "sdb1", FmtExt4, "DATA", &out); err != nil {
		t.Fatal(err)
	}
	if len(l.unmounted) != 1 || l.unmounted[0] != "/tmp/mnt/DATA" || len(l.cmds) != 1 ||
		l.cmds[0] != "mkfs.ext4 -F -b 4096 -m 0 -O ^metadata_csum,^64bit,^orphan_file,^has_journal -L DATA /dev/sdb1" || l.ensured[0] != "mkfs.ext4" {
		t.Fatalf("формат DATA: %+v", l)
	}
	if err := FormatPart(ctx, "sdb2", FmtExfat, "SHARE", &out); err != nil || l.cmds[1] != "mkfs.exfat -L SHARE /dev/sdb2" {
		t.Fatalf("exfat: %v %+v", err, l.cmds)
	}
}

func TestUnmountEjectSwapMount(t *testing.T) {
	l := fakeOps(t)
	var out bytes.Buffer
	ctx := context.Background()
	if err := Unmount(ctx, "sda1", &out); err == nil || !strings.Contains(err.Error(), "Entware") {
		t.Fatalf("/opt: %v", err)
	}
	if err := Eject(ctx, "sda", &out); err == nil || !strings.Contains(err.Error(), "Entware") {
		t.Fatalf("eject /opt-диска: %v", err)
	}
	l.busy = true
	if err := Unmount(ctx, "sdb1", &out); err == nil || !strings.Contains(err.Error(), "занят") {
		t.Fatalf("busy: %v", err)
	}
	l.busy = false
	if err := Eject(ctx, "sdb", &out); err != nil || l.deleted != filepath.Join(sysBlock, "sdb/device/delete") || len(l.unmounted) != 1 {
		t.Fatalf("eject: %v %+v", err, l)
	}
	if err := Eject(ctx, "sdb1", &out); err == nil {
		t.Fatal("eject раздела — отказ")
	}
	if err := Swap(ctx, "sdb1", true, &out); err == nil {
		t.Fatal("swap на ext4 — отказ")
	}
	if err := Swap(ctx, "sda2", false, &out); err != nil || len(l.swapoff) != 1 {
		t.Fatalf("swapoff: %v %+v", err, l.swapoff)
	}
	if dir, err := MountPart(ctx, "sdb2", &out); err != nil || dir != "/tmp/mnt/SHARE" || l.cmds[len(l.cmds)-1] != "mount /dev/sdb2 /tmp/mnt/SHARE exfat" {
		t.Fatalf("mount: %q %v %v", dir, err, l.cmds)
	}
	if _, err := MountPart(ctx, "sda2", &out); err == nil {
		t.Fatal("swap не монтируется")
	}
	if err := CheckFS(ctx, "sdb2", &out); err == nil {
		t.Fatal("e2fsck только для ext")
	}
	if err := CheckFS(ctx, "sdb1", &out); err != nil || l.cmds[len(l.cmds)-1] != "e2fsck -n -f /dev/sdb1" {
		t.Fatalf("fsck: %v %v", err, l.cmds)
	}
	if err := Relabel(ctx, "sdb2", "DATA", &out); err == nil {
		t.Fatal("exFAT метка — только форматированием")
	}
	if err := Relabel(ctx, "sdb1", "APPS", &out); err != nil || l.cmds[len(l.cmds)-1] != "tune2fs -L APPS /dev/sdb1" {
		t.Fatalf("relabel: %v %v", err, l.cmds)
	}
}

func TestPresets(t *testing.T) {
	const gb = 1000 * 1000 * 1000
	roles := func(p []PartPlan) string {
		var s []string
		for _, x := range p {
			s = append(s, x.Label+"/"+x.FS)
		}
		return strings.Join(s, " ")
	}
	for _, c := range []struct {
		preset string
		size   uint64
		want   string
	}{
		{PresetAppsData, 32 * gb, "APPS/ext4 DATA/ext4"},
		{PresetAppsData, 2 * gb, "APPS/ext4 DATA/ext4"},
		{PresetAppsBackupData, 32 * gb, "APPS/ext4 BACKUP/ext4 DATA/ext4"},
		{PresetAppsSwapData, 8 * gb, "APPS/ext4 SWAP/linux-swap DATA/ext4"},
		{PresetSingleExt4, 8 * gb, "RTK/ext4"},
		{PresetSingleExfat, 8 * gb, "SHARE/exfat"},
		{PresetAppsBackupData, 600 * 1000 * 1000, ""},
		{"zz", 8 * gb, ""},
	} {
		p := Plan(PlanOptions{DiskBytes: c.size, Preset: c.preset})
		if roles(p) != c.want {
			t.Fatalf("%s %d: %q", c.preset, c.size, roles(p))
		}
		var sum uint64
		for i, x := range p {
			if x.StartMiB%4 != 0 || x.Num != i+1 || (i > 0 && x.StartMiB != p[i-1].EndMiB) {
				t.Fatalf("выравнивание/порядок: %+v", p)
			}
			sum += x.SizeBytes
		}
		if len(p) > 1 && (p[len(p)-1].SizeBytes < 256*mib || sum > c.size) {
			t.Fatalf("DATA < 256 МиБ или больше диска: %+v", p)
		}
	}
	if !strings.Contains(LayoutText(Plan(PlanOptions{DiskBytes: 8 * gb, Preset: PresetAppsSwapData, RAMMiB: 512})), "512 МБ ОЗУ") {
		t.Fatal("предупреждение о swap при большой RAM")
	}
}

// Все программы, которые запускает модуль, ставятся из Entware по BinPkg.
func TestBinPkgCoversStorageTools(t *testing.T) {
	bins := append([]string{"e2fsck", "tune2fs", "swaplabel", "blkid", "lsblk", "swapon", "swapoff", "wipefs", "sfdisk", "fuser", "fdisk"}, PrepareTools...)
	for _, f := range []string{FmtExt4, FmtExfat, FmtSwap} {
		bins = append(bins, FormatTools(f)...)
	}
	for _, s := range PrepareSteps("sdz", Plan(PlanOptions{DiskBytes: 32e9, Preset: PresetAppsSwapData}), true) {
		bins = append(bins, s[0])
	}
	bins = append(bins, PrepareSteps("sdz", Plan(PlanOptions{DiskBytes: 32e9, Preset: PresetSingleExfat}), true)[2][0])
	for _, b := range bins {
		if deps.BinPkg[b] == "" {
			t.Fatalf("нет пакета для %s", b)
		}
	}
	for b, p := range map[string]string{"mkfs.exfat": "exfat-mkfs", "mkswap": "swap-utils", "blockdev": "blockdev", "fuser": "psmisc", "mkfs.ext4": "e2fsprogs"} {
		if deps.BinPkg[b] != p {
			t.Fatalf("%s → %s, want %s", b, deps.BinPkg[b], p)
		}
	}
}

func TestRuntimeSizes(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt/share/rtk"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/share/rtk/clo"), make([]byte, 3000), 0o755)
	pkgs := ParseStatus([]byte("Package: openssh-client\nStatus: install user installed\nInstalled-Size: 500\n\nPackage: libnghttp2\nStatus: install ok installed\nInstalled-Size: 70\n\nPackage: zlib\nStatus: install ok installed\nInstalled-Size: 60\n\nPackage: libopenssl\nStatus: install ok installed\nInstalled-Size: 900\n\nPackage: other\nStatus: install ok installed\nInstalled-Size: 1\n"))
	got := map[string]uint64{}
	for _, p := range RuntimeSizes(root, pkgs) {
		got[p.Name] = p.Size
	}
	if len(got) != 5 || got["clo"] != 3000 || got["openssh-client"] != 500 || got["libopenssl"] != 900 || got["zlib"] != 60 || got["libnghttp2"] != 70 {
		t.Fatalf("runtime: %v", got)
	}
}
