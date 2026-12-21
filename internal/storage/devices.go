package storage

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Учёт USB-дисков для бота и CLI: диск → его разделы, у каждого раздела — ФС и метка (читаются из
// заголовка раздела самим rtk, без blkid), место, точка монтирования, активный swap, роль по метке и
// признак «здесь Entware (/opt)». Только чтение.

// Роли для экрана (по метке / ФС).
const (
	UseApps   = "apps"
	UseBackup = "backup"
	UseData   = "data"
	UseSwap   = "swap"
)

// PartView — раздел USB-диска.
type PartView struct {
	Dev, Name           string // /dev/sda1, sda1
	Num                 int
	Label, FS           string // FS: ext4 | ext3 | ext2 | exfat | vfat | ntfs | swap | ""
	Size                uint64
	Mount               *Mount
	Swap                bool   // активен как swap (/proc/swaps)
	SwapTotal, SwapUsed uint64 // байт, из /proc/swaps
	IsOpt               bool   // здесь Entware (/opt) — форматировать/отключать нельзя
	System              bool   // смонтирован как / или /storage
	Use                 string
}

// DiskView — USB-диск с разделами.
type DiskView struct {
	Name, Dev        string // sda, /dev/sda
	Model, Vendor    string
	Transport        string // usb | ""
	USB              string // "USB 2.0" | "USB 3.0" | "" (по скорости порта)
	Size             uint64
	Removable        bool
	Parts            []PartView
	HostsOpt, System bool
}

// Mounted — раздел смонтирован.
func (p PartView) Mounted() bool { return p.Mount != nil }

// Protected — раздел нельзя трогать (Entware или система).
func (p PartView) Protected() bool { return p.IsOpt || p.System }

// Protected — на диске Entware или системные разделы.
func (d DiskView) Protected() bool { return d.HostsOpt || d.System }

// Title — «sda · SanDisk Ultra · 29.8 GiB».
func (d DiskView) Title() string {
	t := d.Name
	if m := strings.TrimSpace(strings.TrimSpace(d.Vendor) + " " + d.Model); m != "" {
		t += " · " + m
	}
	return t + " · " + Human(d.Size)
}

// Part — раздел по имени (sda1).
func (d DiskView) Part(name string) (PartView, bool) {
	for _, p := range d.Parts {
		if p.Name == name {
			return p, true
		}
	}
	return PartView{}, false
}

var (
	sysBlock   = "/sys/block"
	procSwaps  = "/proc/swaps"
	devPrefix  = "/dev/"
	optReal    = func() string { return optDevice() }
	probeDev   = probeFile
	partNameRe = regexp.MustCompile(`^(sd[a-z])([0-9]+)$`)
	diskNameRe = regexp.MustCompile(`^sd[a-z]$`)
)

// Inventory — все USB-диски sd* с разделами.
func Inventory() []DiskView {
	ms, _ := Mounts()
	return buildInventory(Disks(), ms, activeSwaps(procSwaps), optReal(), probeDev)
}

// FindDisk — диск по имени (sda) из свежего списка.
func FindDisk(name string) (DiskView, bool) {
	for _, d := range Inventory() {
		if d.Name == name {
			return d, true
		}
	}
	return DiskView{}, false
}

func buildInventory(disks []Disk, ms []Mount, swaps map[string]bool, optDev string, probe func(string) (string, string)) []DiskView {
	swapUse := swapUsage(procSwaps)
	var out []DiskView
	for _, d := range disks {
		dv := DiskView{Name: d.Name, Dev: devPrefix + d.Name, Model: d.Model, Size: d.SizeBytes, Removable: d.Removable}
		base := filepath.Join(sysBlock, d.Name)
		dv.Vendor = strings.TrimSpace(readStr(base + "/device/vendor"))
		if l, err := filepath.EvalSymlinks(base); err == nil && strings.Contains(l, "/usb") {
			dv.Transport = "usb"
			dv.USB = USBVersion(usbSpeed(d.Name))
		}
		for _, pn := range d.Parts {
			m := partNameRe.FindStringSubmatch(pn)
			if m == nil || m[1] != d.Name {
				continue
			}
			p := PartView{Dev: devPrefix + pn, Name: pn, Swap: swaps[devPrefix+pn]}
			if u, ok := swapUse[p.Dev]; ok {
				p.SwapTotal, p.SwapUsed = u[0], u[1]
			}
			for _, c := range m[2] {
				p.Num = p.Num*10 + int(c-'0')
			}
			p.Size = readUint(filepath.Join(base, pn, "size")) * 512
			for i := range ms {
				if ms[i].Dev != p.Dev {
					continue
				}
				mm := ms[i]
				if p.Mount == nil || mm.Dir == "/opt" {
					p.Mount = &mm
				}
				switch {
				case mm.Dir == "/opt" || strings.HasPrefix(mm.Dir, "/opt/"):
					p.IsOpt = true
				case mm.Dir == "/" || mm.Dir == "/storage" || strings.HasPrefix(mm.Dir, "/storage/"):
					p.System = true
				}
			}
			if optDev != "" && optDev == p.Dev {
				p.IsOpt = true
			}
			p.FS, p.Label = probe(p.Dev)
			if p.FS == "" && p.Mount != nil {
				p.FS = p.Mount.FS
			}
			if p.Swap {
				p.FS = "swap"
			}
			p.Use = UseOf(p.Label, p.FS)
			dv.HostsOpt = dv.HostsOpt || p.IsOpt
			dv.System = dv.System || p.System
			dv.Parts = append(dv.Parts, p)
		}
		sort.Slice(dv.Parts, func(i, j int) bool { return dv.Parts[i].Num < dv.Parts[j].Num })
		out = append(out, dv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// UseOf — роль раздела по метке и ФС.
func UseOf(label, fs string) string {
	l := strings.ToUpper(label)
	switch {
	case fs == "swap" || l == "SWAP":
		return UseSwap
	case l == "BACKUP" || strings.HasPrefix(l, "BACKUP"):
		return UseBackup
	case l == "APPS" || l == "RTK" || l == "ENTWARE" || l == "OPT":
		return UseApps
	case l == "DATA" || l == "SHARE" || l == "USER":
		return UseData
	}
	return ""
}

// UseBadge — значок роли.
func UseBadge(use string) string {
	return map[string]string{UseApps: "📦 Приложения", UseBackup: "🛡 Бэкапы", UseData: "📂 Данные", UseSwap: "⚡ Swap"}[use]
}

func activeSwaps(path string) map[string]bool {
	out := map[string]bool{}
	b, _ := os.ReadFile(path)
	for i, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); i > 0 && len(f) > 0 {
			out[f[0]] = true
		}
	}
	return out
}

// probeFile читает начало раздела и определяет ФС и метку.
func probeFile(dev string) (string, string) {
	f, err := os.Open(dev)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.ReadAt(buf, 0)
	head := buf[:n]
	fs, label := ProbeFS(head)
	if fs == "exfat" { // метка exFAT — в корневом каталоге: смещение по полям загрузочного сектора
		label = exfatLabel(f, head)
	}
	return fs, label
}

// ProbeFS — ФС и метка по первым 4096 байтам раздела (ext2/3/4, swap, exFAT, FAT, NTFS).
func ProbeFS(b []byte) (fs, label string) {
	at := func(off int, s string) bool { return len(b) >= off+len(s) && string(b[off:off+len(s)]) == s }
	cstr := func(off, n int) string {
		if len(b) < off+n {
			return ""
		}
		s := b[off : off+n]
		if i := bytes.IndexByte(s, 0); i >= 0 {
			s = s[:i]
		}
		return strings.TrimSpace(string(s))
	}
	switch {
	case len(b) >= 4096 && at(4086, "SWAPSPACE2") || at(4086, "SWAP-SPACE"):
		return "swap", cstr(1024+28, 16)
	case len(b) >= 1024+0x3a && binary.LittleEndian.Uint16(b[1024+0x38:]) == 0xEF53:
		sb := b[1024:]
		compat, incompat := binary.LittleEndian.Uint32(sb[0x5C:]), binary.LittleEndian.Uint32(sb[0x60:])
		fs = "ext2"
		if compat&compatHasJournal != 0 {
			fs = "ext3"
		}
		if incompat&^0x6 != 0 { // extents/flex_bg/64bit… — ext4
			fs = "ext4"
		}
		return fs, cstr(1024+0x78, 16)
	case at(3, "EXFAT   "):
		return "exfat", ""
	case at(3, "NTFS    "):
		return "ntfs", ""
	case at(82, "FAT32   "):
		return "vfat", cstr(71, 11)
	case at(54, "FAT16   ") || at(54, "FAT12   "):
		return "vfat", cstr(43, 11)
	}
	return "", ""
}

// exfatLabel ищет запись метки тома (0x83) в первом кластере корневого каталога.
func exfatLabel(f *os.File, boot []byte) string {
	if len(boot) < 112 {
		return ""
	}
	heapOff := uint64(binary.LittleEndian.Uint32(boot[88:]))
	rootClu := uint64(binary.LittleEndian.Uint32(boot[96:]))
	bps, spc := uint64(1)<<boot[108], uint64(1)<<boot[109]
	if rootClu < 2 || bps < 512 || bps > 4096 || spc > 1<<16 {
		return ""
	}
	buf := make([]byte, 32*32)
	off := int64((heapOff + (rootClu-2)*spc) * bps)
	n, _ := f.ReadAt(buf, off)
	return ExfatLabelFromDir(buf[:n])
}

// ExfatLabelFromDir — метка из записей корневого каталога exFAT.
func ExfatLabelFromDir(b []byte) string {
	for i := 0; i+32 <= len(b); i += 32 {
		if b[i] == 0x83 {
			n := int(b[i+1])
			if n > 11 {
				n = 11
			}
			r := make([]rune, 0, n)
			for k := 0; k < n; k++ {
				r = append(r, rune(binary.LittleEndian.Uint16(b[i+2+2*k:])))
			}
			return string(r)
		}
		if b[i] == 0 {
			break
		}
	}
	return ""
}

// FSName — название ФС для людей.
func FSName(fs string) string {
	switch fs {
	case "":
		return "без ФС"
	case "exfat":
		return "exFAT"
	case "vfat":
		return "FAT32"
	case "ntfs":
		return "NTFS"
	}
	return fs
}

// USBVersion — «USB 2.0» по скорости порта в Мбит/с ("" — неизвестно).
func USBVersion(mbit string) string {
	return map[string]string{"1.5": "USB 1.0", "12": "USB 1.1", "480": "USB 2.0", "5000": "USB 3.0", "10000": "USB 3.1", "20000": "USB 3.2"}[mbit]
}

// swapUsage — размер и занятость swap-разделов из /proc/swaps (байт).
func swapUsage(path string) map[string][2]uint64 {
	out := map[string][2]uint64{}
	b, _ := os.ReadFile(path)
	for i, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if i == 0 || len(f) < 4 {
			continue
		}
		var size, used uint64
		fmt.Sscan(f[2], &size)
		fmt.Sscan(f[3], &used)
		out[f[0]] = [2]uint64{size << 10, used << 10}
	}
	return out
}
