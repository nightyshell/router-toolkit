package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeProc(t *testing.T, mounts, swaps string) string {
	t.Helper()
	d := t.TempDir()
	om, os_ := mountsPath, procSwaps
	mountsPath, procSwaps = filepath.Join(d, "mounts"), filepath.Join(d, "swaps")
	os.WriteFile(mountsPath, []byte(mounts), 0o644)
	os.WriteFile(procSwaps, []byte("Filename Type Size Used Priority\n"+swaps), 0o644)
	t.Cleanup(func() { mountsPath, procSwaps = om, os_ })
	return d
}

func TestIsMountedBoundaries(t *testing.T) {
	fakeProc(t, "/dev/sda2 /tmp/mnt/x ext4 rw 0 0\n/dev/sdb10 /tmp/mnt/y ext4 rw 0 0\n", "")
	for dev, want := range map[string]bool{
		"/dev/sda": true, "/dev/sda2": true, "/dev/sda1": false,
		"/dev/sdb": true, "/dev/sdb1": false, "/dev/sdb10": true, "/dev/sd": false,
	} {
		if got := IsMounted(dev); got != want {
			t.Errorf("IsMounted(%s) = %v, want %v", dev, got, want)
		}
	}
	fakeProc(t, "/dev/sda10 /tmp/mnt/y ext4 rw 0 0\n", "")
	if IsMounted("/dev/sda1") {
		t.Fatal("sda1 не должен совпадать с sda10")
	}
}

func TestDiskPartsInUseOrder(t *testing.T) {
	fakeProc(t, "/dev/sda2 /tmp/mnt/x ext4 rw 0 0\n/dev/sdb1 /tmp/mnt/z ext4 rw 0 0\n/dev/sda3 /tmp/mnt/w ext4 rw 0 0\n",
		"/dev/sda1 partition 1 0 -1\n")
	got := diskPartsInUse(Disk{Name: "sda", Parts: []string{"sda1", "sda2"}})
	if strings.Join(got, ",") != "/dev/sda1,/dev/sda2,/dev/sda3" {
		t.Fatal(got)
	}
}

func TestReleaseSwapOff(t *testing.T) {
	fakeProc(t, "", "/dev/sda1 partition 1 0 -1\n")
	old := sysSwapoff
	defer func() { sysSwapoff = old }()
	var called []string
	sysSwapoff = func(dev string) error {
		called = append(called, dev)
		os.WriteFile(procSwaps, []byte("Filename Type Size Used Priority\n"), 0o644)
		return nil
	}
	var out bytes.Buffer
	if err := Release(context.Background(), &PartInfo{Dev: "/dev/sda1"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(called) != 1 || called[0] != "/dev/sda1" || !strings.Contains(out.String(), "swap") {
		t.Fatal(called, out.String())
	}
	// swapoff не сработал и swap остался — ошибка, а не тихий успех
	os.WriteFile(procSwaps, []byte("Filename Type Size Used Priority\n/dev/sda1 partition 1 0 -1\n"), 0o644)
	sysSwapoff = func(string) error { return errors.New("busy") }
	if err := Release(context.Background(), &PartInfo{Dev: "/dev/sda1"}, &out); err == nil || !strings.Contains(err.Error(), "swap") {
		t.Fatal("ожидалась ошибка", err)
	}
}

func TestReleaseMountedPartitionExact(t *testing.T) {
	fakeProc(t, "/dev/sda2 /tmp/mnt/x ext4 rw 0 0\n", "")
	old := sysUnmount
	defer func() { sysUnmount = old }()
	var um []string
	sysUnmount = func(dir string) error {
		um = append(um, dir)
		os.WriteFile(mountsPath, nil, 0o644)
		return nil
	}
	// раздел sda2 смонтирован, p.Mount не заполнен (как в конструкторе) — umount всё равно вызывается
	if err := Release(context.Background(), &PartInfo{Dev: "/dev/sda2"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(um) != 1 || um[0] != "/tmp/mnt/x" {
		t.Fatal(um)
	}
	// sda1 не смонтирован, хотя sda2 смонтирован — сразу успех
	os.WriteFile(mountsPath, []byte("/dev/sda2 /tmp/mnt/x ext4 rw 0 0\n"), 0o644)
	um = nil
	if err := Release(context.Background(), &PartInfo{Dev: "/dev/sda1"}, &bytes.Buffer{}); err != nil || len(um) != 0 {
		t.Fatal(err, um)
	}
}
