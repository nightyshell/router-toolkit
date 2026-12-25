// Package storage: накопители — список дисков и разделов (/sys/block,
// /proc/mounts), свободное место (statfs), SMART/форматирование через
// внешние утилиты Entware (e2fsprogs, fdisk/parted, smartmontools) — ставятся по требованию.
package storage

import (
	"bufio"
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/deps"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type Mount struct {
	Dev, Dir, FS       string
	Total, Free, Avail uint64
}

func Mounts() ([]Mount, error) {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Mount
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 {
			continue
		}
		dev, dir, typ := fs[0], fs[1], fs[2]
		if !(strings.HasPrefix(dev, "/dev/") || typ == "ubifs") {
			continue
		}
		m := Mount{Dev: dev, Dir: dir, FS: typ}
		var st syscall.Statfs_t
		if syscall.Statfs(dir, &st) == nil {
			bs := uint64(st.Bsize)
			m.Total, m.Free, m.Avail = st.Blocks*bs, st.Bfree*bs, st.Bavail*bs
		}
		out = append(out, m)
	}
	return out, sc.Err()
}

type Disk struct {
	Name      string
	SizeBytes uint64
	Removable bool
	Model     string
	Parts     []string
}

// Disks: только блочные устройства sd* (USB/SATA). mtd/ubi/mmcblk внутренней
// памяти намеренно не показываем, чтобы их нельзя было случайно отформатировать.
func Disks() []Disk {
	var out []Disk
	ents, _ := filepath.Glob(filepath.Join(sysBlock, "sd*"))
	for _, p := range ents {
		d := Disk{Name: filepath.Base(p)}
		d.SizeBytes = readUint(p+"/size") * 512
		d.Removable = readUint(p+"/removable") == 1
		d.Model = strings.TrimSpace(readStr(p + "/device/model"))
		parts, _ := filepath.Glob(p + "/" + d.Name + "*")
		for _, pp := range parts {
			d.Parts = append(d.Parts, filepath.Base(pp))
		}
		out = append(out, d)
	}
	return out
}

// mountsPath — /proc/mounts (подменяется в тестах).
var mountsPath = "/proc/mounts"

// IsMounted — устройство смонтировано. Для целого диска (/dev/sda) — также если смонтирован любой его
// раздел (/dev/sda1…). Совпадение только точное или «диск + номер раздела»: /dev/sda1 не совпадает с /dev/sda10.
func IsMounted(dev string) bool {
	b, err := os.ReadFile(mountsPath)
	if err != nil {
		return false
	}
	whole := isWholeDisk(dev)
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		if f[0] == dev || (whole && isPartOf(f[0], dev)) {
			return true
		}
	}
	return false
}

func isWholeDisk(dev string) bool {
	b := strings.TrimPrefix(dev, "/dev/")
	return strings.HasPrefix(b, "sd") && b[len(b)-1] >= 'a' && b[len(b)-1] <= 'z'
}

// isPartOf — part это раздел диска disk (/dev/sda1 у /dev/sda).
func isPartOf(part, disk string) bool {
	if !strings.HasPrefix(part, disk) || len(part) == len(disk) {
		return false
	}
	for _, c := range part[len(disk):] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// mountOf — точка монтирования устройства (точное совпадение).
func mountOf(dev string) *Mount {
	b, err := os.ReadFile(mountsPath)
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) >= 3 && f[0] == dev {
			return &Mount{Dev: f[0], Dir: f[1], FS: f[2]}
		}
	}
	return nil
}

// swapActive — устройство включено как swap (/proc/swaps).
func swapActive(dev string) bool {
	_, ok := swapUsage(procSwaps)[dev]
	return ok
}

// FormatExt4 форматирует раздел USB-накопителя. Защиты:
// только /dev/sdXN, раздел не смонтирован, раздел не содержит /opt.
// Опции — см. mkfsArgs (совместимость со старыми ядрами 3.4/3.10, как во Flashkeen).
func FormatExt4(ctx context.Context, dev, label string, out io.Writer) error {
	if !strings.HasPrefix(dev, "/dev/sd") || len(dev) < 9 {
		return fmt.Errorf("разрешены только разделы /dev/sdXN, получено %q", dev)
	}
	if IsMounted(dev) {
		return fmt.Errorf("%s смонтирован — сначала извлеките накопитель в веб-интерфейсе", dev)
	}
	if err := deps.EnsureBins(ctx, out, "mkfs.ext4"); err != nil {
		return err
	}
	a := mkfsArgs(dev, label, true)
	cmd := exec.CommandContext(ctx, a[0], a[1:]...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

func Human(b uint64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(u), 0
	for n := b / u; n >= u; n /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func readStr(p string) string { b, _ := os.ReadFile(p); return string(b) }
func readUint(p string) uint64 {
	v, _ := strconv.ParseUint(strings.TrimSpace(readStr(p)), 10, 64)
	return v
}
