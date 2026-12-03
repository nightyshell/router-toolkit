package storage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Severity находки.
type Severity int

const (
	Info Severity = iota
	Warn
	Bad
)

func (s Severity) Icon() string { return [...]string{"ℹ️", "⚠️", "❌"}[s] }

// Finding — что увидели, человеческим языком, плюс сырые доказательства.
type Finding struct {
	Code     string // машинный код, по нему советчик подбирает варианты
	Severity Severity
	Text     string
	Evidence string
}

// PartInfo — состояние одного раздела USB-накопителя.
type PartInfo struct {
	Dev       string // /dev/sda1
	Disk      string // sda
	SizeBytes uint64
	StartSect uint64
	Mount     *Mount
	MountOpts string
	ReadOnly  bool
	SB        *Superblock
	IsOpt     bool // здесь живёт /opt (Entware) — разрушительные действия запрещены
	USBSpeed  string
	Findings  []Finding
}

// kmsg-шаблоны типичных сбоев USB-накопителей (тексты сообщений ядра Linux).
var kmsgPatterns = []struct {
	re   *regexp.Regexp
	code string
	text string
}{
	{regexp.MustCompile(`(?i)(Buffer )?I/O error.*dev (sd[a-z]+)`), "io_error", "ядро фиксировало ошибки ввода-вывода на накопителе"},
	{regexp.MustCompile(`EXT4-fs error`), "ext4_error", "драйвер ext4 сообщал об ошибках файловой системы"},
	{regexp.MustCompile(`(?i)remounting filesystem read-only`), "remount_ro", "ФС переводилась в режим только чтения после ошибки"},
	{regexp.MustCompile(`(?i)usb \S+: reset (high|full|super)-speed`), "usb_reset", "USB-устройство сбрасывалось (часто — питание, кабель/хаб или перегрев флешки)"},
	{regexp.MustCompile(`(?i)over-current`), "overcurrent", "порт USB сообщал о превышении тока — недостаток питания"},
	{regexp.MustCompile(`(?i)USB disconnect`), "usb_disconnect", "накопитель отключался"},
	{regexp.MustCompile(`(?i)JBD2: .*error|journal .*abort`), "jbd2_error", "ошибки журнала ext4 (JBD2)"},
}

// ScanKernelLog читает кольцевой буфер ядра (syslog(2) / klogctl, нужен root).
func ScanKernelLog(disk string) []Finding {
	buf := make([]byte, 256<<10)
	n, err := syscall.Klogctl(3, buf) // SYSLOG_ACTION_READ_ALL
	if err != nil || n <= 0 {
		return []Finding{{Code: "kmsg_unavailable", Severity: Info, Text: "журнал ядра недоступен (нужен root)", Evidence: fmt.Sprint(err)}}
	}
	counts := map[string]int{}
	last := map[string]string{}
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		for _, p := range kmsgPatterns {
			if p.re.MatchString(line) {
				if p.code == "io_error" && disk != "" && !strings.Contains(line, disk) {
					continue
				}
				counts[p.code]++
				last[p.code] = strings.TrimSpace(line)
			}
		}
	}
	var out []Finding
	for _, p := range kmsgPatterns {
		if c := counts[p.code]; c > 0 {
			sev := Warn
			if p.code == "io_error" || p.code == "remount_ro" || p.code == "ext4_error" {
				sev = Bad
			}
			out = append(out, Finding{Code: p.code, Severity: sev,
				Text: fmt.Sprintf("%s (%d раз с момента загрузки)", p.text, c), Evidence: last[p.code]})
		}
	}
	return out
}

// InspectPartitions собирает сведения обо всех разделах sd*.
func InspectPartitions() []*PartInfo {
	mounts, _ := Mounts()
	opts := mountOptions()
	var out []*PartInfo
	for _, d := range Disks() {
		speed := usbSpeed(d.Name)
		for _, p := range d.Parts {
			pi := &PartInfo{Dev: "/dev/" + p, Disk: d.Name, USBSpeed: speed}
			base := "/sys/block/" + d.Name + "/" + p
			pi.SizeBytes = readUint(base+"/size") * 512
			pi.StartSect = readUint(base + "/start")
			for i := range mounts {
				if mounts[i].Dev == pi.Dev {
					m := mounts[i]
					pi.Mount = &m
					pi.MountOpts = opts[m.Dir]
					pi.ReadOnly = strings.HasPrefix(pi.MountOpts, "ro") || strings.Contains(pi.MountOpts, ",ro,") || strings.HasSuffix(pi.MountOpts, ",ro")
					if m.Dir == "/opt" {
						pi.IsOpt = true
					}
				}
				if mounts[i].Dir == "/opt" && mounts[i].Dev == pi.Dev {
					pi.IsOpt = true
				}
			}
			pi.SB, _ = ReadSuperblock(pi.Dev)
			pi.Findings = analyze(pi)
			out = append(out, pi)
		}
	}
	return out
}

func analyze(p *PartInfo) []Finding {
	var f []Finding
	if p.StartSect%2048 != 0 {
		f = append(f, Finding{"misaligned", Warn,
			"раздел не выровнен по 1 МиБ — флешка делает лишние циклы чтения-записи, это медленнее и быстрее её изнашивает",
			fmt.Sprintf("начало раздела: сектор %d", p.StartSect)})
	}
	if p.SB == nil {
		f = append(f, Finding{"not_ext", Warn, "раздел не ext2/3/4 (FAT32/NTFS/exFAT): для Entware нужен ext4 — нет прав доступа и симлинков, хуже устойчивость к сбоям", ""})
		return f
	}
	sb := p.SB
	if sb.Dirty() {
		f = append(f, Finding{"fs_errors", Bad, "в суперблоке записаны ошибки файловой системы — нужна проверка e2fsck",
			fmt.Sprintf("state=%d error_count=%d", sb.State, sb.ErrorCount)})
	}
	if sb.MetadataCsum() || sb.Is64bit() || sb.OrphanFile() {
		f = append(f, Finding{"new_features", Warn,
			"ФС создана с новыми возможностями ext4 (metadata_csum/64bit/orphan_file), которые старые ядра роутеров (3.4/3.10) могут не поддерживать полностью — частая причина «не монтируется» после форматирования на ПК",
			fmt.Sprintf("compat=%#x incompat=%#x ro_compat=%#x", sb.Compat, sb.Incompat, sb.ROCompat)})
	}
	if sb.HasJournal() {
		f = append(f, Finding{"journal_on", Info, "журнал ext4 включён: надёжнее при пропадании питания, но больше записей на флешку", ""})
	} else {
		f = append(f, Finding{"journal_off", Info, "журнал выключен: меньше записей, но при внезапном отключении питания выше риск повреждения — после сбоев обязательно e2fsck", ""})
	}
	if sb.Errors != ErrorsRemountRO {
		f = append(f, Finding{"errors_behavior", Info, "при ошибке ФС ядро продолжит писать (errors=continue) — безопаснее переводить в «только чтение»", fmt.Sprintf("s_errors=%d", sb.Errors)})
	}
	if p.ReadOnly {
		f = append(f, Finding{"mounted_ro", Bad, "раздел смонтирован только для чтения — обычно это реакция ядра на ошибку", p.MountOpts})
	}
	if p.Mount != nil && !strings.Contains(p.MountOpts, "noatime") && !strings.Contains(p.MountOpts, "relatime") {
		f = append(f, Finding{"atime", Warn, "обновление времени доступа при каждом чтении (atime) — лишние записи", p.MountOpts})
	}
	if p.Mount != nil && p.Mount.Total > 0 && float64(p.Mount.Avail)/float64(p.Mount.Total) < 0.1 {
		f = append(f, Finding{"low_space", Warn, "осталось меньше 10% места — флешкам тяжело при заполнении, растёт износ", Human(p.Mount.Avail)})
	}
	if p.USBSpeed != "" && p.USBSpeed != "480" && p.USBSpeed != "5000" && p.USBSpeed != "10000" {
		f = append(f, Finding{"usb_slow", Warn, "накопитель работает на низкой скорости USB (возможно, плохой контакт/хаб)", p.USBSpeed + " Мбит/с"})
	}
	return f
}

func mountOptions() map[string]string {
	out := map[string]string{}
	b, _ := os.ReadFile("/proc/mounts")
	for _, l := range strings.Split(string(b), "\n") {
		fs := strings.Fields(l)
		if len(fs) >= 4 {
			out[fs[1]] = fs[3]
		}
	}
	return out
}

// usbSpeed: /sys/block/sdX -> .../usbN/N-M/speed (Мбит/с).
func usbSpeed(disk string) string {
	p, err := filepath.EvalSymlinks("/sys/block/" + disk)
	if err != nil {
		return ""
	}
	for d := p; d != "/" && d != "."; d = filepath.Dir(d) {
		if b, err := os.ReadFile(d + "/speed"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// RWTestResult — итог теста записи/чтения.
type RWTestResult struct {
	MB                int
	WriteMBs, ReadMBs float64
	OK                bool
	Err               string
}

// RWTest пишет случайные данные файлом в dir с fsync, сбрасывает page cache
// (/proc/sys/vm/drop_caches, root) и читает обратно со сверкой SHA-256.
// Не заменяет f3 (проверку поддельного объёма), но ловит сбои чтения/записи.
func RWTest(dir string, mb int) RWTestResult {
	r := RWTestResult{MB: mb}
	path := filepath.Join(dir, ".rtk-rwtest.bin")
	defer os.Remove(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	chunk := make([]byte, 1<<20)
	h := sha256.New()
	start := time.Now()
	for i := 0; i < mb; i++ {
		rand.Read(chunk)
		h.Write(chunk)
		if _, err := f.Write(chunk); err != nil {
			f.Close()
			r.Err = "запись: " + err.Error()
			return r
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		r.Err = "fsync: " + err.Error()
		return r
	}
	f.Close()
	r.WriteMBs = float64(mb) / time.Since(start).Seconds()
	want := h.Sum(nil)
	os.WriteFile("/proc/sys/vm/drop_caches", []byte("1"), 0) // best effort
	start = time.Now()
	rf, err := os.Open(path)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	h2 := sha256.New()
	if _, err := io.Copy(h2, rf); err != nil {
		rf.Close()
		r.Err = "чтение: " + err.Error()
		return r
	}
	rf.Close()
	r.ReadMBs = float64(mb) / time.Since(start).Seconds()
	r.OK = bytes.Equal(want, h2.Sum(nil))
	if !r.OK {
		r.Err = "прочитанные данные не совпали с записанными — флешка повреждает данные"
	}
	return r
}

func (r RWTestResult) String() string {
	if r.Err != "" {
		return fmt.Sprintf("❌ тест %d МБ: %s", r.MB, r.Err)
	}
	return fmt.Sprintf("✅ тест %d МБ: запись %.1f МБ/с, чтение %.1f МБ/с, данные совпали", r.MB, r.WriteMBs, r.ReadMBs)
}

func itoa(u uint64) string { return strconv.FormatUint(u, 10) }
