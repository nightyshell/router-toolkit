package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Мастер подготовки USB-накопителя (v0.1.22): таблица разделов GPT, выравнивание по 4 МиБ,
// разбиение ПО НАЗНАЧЕНИЮ (а не по числу разделов), метки, рекомендация noatime.
// Строится поверх существующего модуля: Release, mkfsArgs, ScanKernelLog.

// Роли разделов. Метки латиницей: KeeneticOS монтирует том в /tmp/mnt/<метка>.
const (
	RoleSingle = "single" // < 1 ГБ (или выбор «один раздел»): ext4 RTK с каталогами apps/, backup/, logs/
	RoleApps   = "apps"   // утилиты и бинарник rtk (ext4 с журналом)
	RoleBackup = "backup" // резервные копии Entware (ext4 с журналом; НИКОГДА не шарится — там токены!)
	RoleData   = "data"   // данные и логи (ext4 без журнала)
	RoleShare  = "share"  // общий/пользовательский раздел для сервисов (SMB/FTP/торрент/DLNA/WebDAV/…): ext4 или exFAT
	RoleSwap   = "swap"   // подкачка 256–512 МиБ: ТОЛЬКО если MemTotal ≤ 256 МБ, с предупреждением об износе флешки

	// Псевдонимы для совместимости.
	RoleUtil = RoleApps
)

var roleLabel = map[string]string{
	RoleSingle: "RTK",
	RoleApps:   "APPS",
	RoleBackup: "BACKUP",
	RoleData:   "DATA",
	RoleShare:  "SHARE",
	RoleSwap:   "SWAP",
}

var roleName = map[string]string{
	RoleSingle: "всё в одном (apps/backup/logs)",
	RoleApps:   "приложения и утилиты",
	RoleBackup: "резервные копии Entware",
	RoleData:   "данные и журналы",
	RoleShare:  "общий раздел (USER/SHARE)",
	RoleSwap:   "файл подкачки (SWAP)",
}

// RoleLabel — метка раздела для роли.
func RoleLabel(role string) string { return roleLabel[role] }

// RoleName — название роли по-русски.
func RoleName(role string) string { return roleName[role] }

// PartPlan — один раздел плана.
type PartPlan struct {
	Num       int
	Role      string
	Label     string
	FS        string // "ext4" | "exfat" | "ntfs" | "linux-swap"
	Journal   bool   // для ext4: с журналом (APPS, BACKUP, RTK) или без (DATA, SHARE)
	StartMiB  uint64 // выровнено по 4 МиБ
	EndMiB    uint64 // 0 — до конца диска, иначе выровнено по 4 МиБ
	SizeBytes uint64
	Dirs      []string // каталоги, которые создаются внутри (для RTK: apps, backup, logs)
	Note      string
}

// PlanOptions — параметры мастера разметки.
type PlanOptions struct {
	DiskBytes    uint64
	OptUsedBytes uint64     // занято в /opt — для расчёта BACKUP = max(512 МиБ, 3 × optUsed)
	RAMMiB       int        // MemTotal роутера (0 — неизвестно); SWAP разрешён только при RAMMiB > 0 && RAMMiB <= 256
	SinglePart   bool       // пользователь выбрал один раздел RTK
	AppsMiB      uint64     // ручной размер APPS (0 — авто)
	BackupMiB    uint64     // ручной размер BACKUP (0 — авто)
	WantShare    bool       // добавить раздел USER/SHARE на больших дисках (> 4 ГБ)
	ShareFS      string     // "ext4" (по умолчанию) или "exfat" (если нужна читаемость на Windows)
	ShareMiB     uint64     // ручной размер SHARE (0 — половина остатка)
	WantSwap     bool       // добавить раздел SWAP (только при RAM ≤ 256 МБ)
	SwapMiB      uint64     // 256..512 МиБ (0 → 256)
	Preset       string     // готовая схема (PresetAppsData…); "" — правило по размеру диска
	Custom       []PartPlan // таблица из конструктора (Draft.Plan); перепроверяется под размер диска
}

const (
	mib      = uint64(1 << 20)
	alignMiB = uint64(4)
)

func align4(v uint64) uint64 {
	if v < alignMiB {
		return alignMiB
	}
	return (v / alignMiB) * alignMiB
}

// PlanLayout — разметка по умолчанию для диска заданного размера (обёртка над Plan).
func PlanLayout(diskBytes uint64) []PartPlan {
	return Plan(PlanOptions{DiskBytes: diskBytes})
}

// Plan — правило разметки по назначению (4 МиБ выравнивание, метки, noatime):
//
//   - < 1 ГБ (или SinglePart): 1 раздел ext4 RTK (с журналом) с каталогами apps/, backup/, logs/.
//   - 1–4 ГБ: APPS (~70 %, ext4 с журналом) + DATA (остаток, ext4 без журнала).
//   - > 4 ГБ: APPS (1–2 ГБ, ext4 с журналом) + BACKUP (max(512 МиБ, 3 × /opt used), ext4 с журналом)
//   - [опционально SWAP 256–512 МиБ, только при RAM ≤ 256 МБ]
//   - [опционально SHARE ext4/exFAT]
//   - DATA (остаток, ext4 без журнала).
func Plan(o PlanOptions) []PartPlan {
	const (
		gb1  = 1000 * 1000 * 1000
		gb4  = 4 * 1000 * 1000 * 1000
		gb16 = 16 * 1000 * 1000 * 1000
	)
	totalMiB := o.DiskBytes / mib
	if totalMiB < 32 {
		return nil
	}
	end := align4(totalMiB - 4) // запас под резервную копию GPT и выравнивание по 4 МиБ
	if end <= alignMiB {
		return nil
	}

	if len(o.Custom) > 0 {
		return customPlan(o.Custom, end)
	}
	if o.Preset != "" {
		return presetPlan(o, end)
	}
	// < 1 ГБ или пользователь выбрал один раздел
	if o.SinglePart || o.DiskBytes < gb1 {
		return []PartPlan{{
			Num:       1,
			Role:      RoleSingle,
			Label:     roleLabel[RoleSingle],
			FS:        "ext4",
			Journal:   true,
			StartMiB:  alignMiB,
			EndMiB:    0,
			SizeBytes: (end - alignMiB) * mib,
			Dirs:      []string{"apps", "backup", "logs"},
			Note:      "noatime; каталоги apps/, backup/, logs/",
		}}
	}

	avail := end - alignMiB
	var out []PartPlan
	start := alignMiB
	add := func(role, fs string, journal bool, szMiB uint64, last bool, note string) {
		p := PartPlan{
			Num:      len(out) + 1,
			Role:     role,
			Label:    roleLabel[role],
			FS:       fs,
			Journal:  journal,
			StartMiB: start,
			Note:     note,
		}
		if last {
			p.EndMiB = end
			p.SizeBytes = (end - start) * mib
		} else {
			sz := align4(szMiB)
			if start+sz >= end {
				sz = align4(end - start)
			}
			p.EndMiB = start + sz
			p.SizeBytes = sz * mib
			start = p.EndMiB
		}
		out = append(out, p)
	}

	// 1–4 ГБ: APPS (~70 %, с журналом) + DATA (остаток, без журнала)
	if o.DiskBytes <= gb4 {
		appsSz := o.AppsMiB
		if appsSz == 0 {
			appsSz = align4(avail * 70 / 100)
		}
		if appsSz >= avail-64 {
			appsSz = align4(avail - 64)
		}
		add(RoleApps, "ext4", true, appsSz, false, "ext4 с журналом, noatime")
		add(RoleData, "ext4", false, 0, true, "ext4 без журнала, noatime")
		return out
	}

	// > 4 ГБ: APPS (1–2 ГБ) + BACKUP (max(512 МиБ, 3× /opt)) + [SWAP] + [SHARE] + DATA
	appsSz := o.AppsMiB
	if appsSz == 0 {
		appsSz = 1024
		if o.DiskBytes > gb16 {
			appsSz = 2048
		}
	}
	appsSz = align4(appsSz)

	backSz := o.BackupMiB
	if backSz == 0 {
		backSz = 512
		if threeX := (o.OptUsedBytes * 3) / mib; threeX > backSz {
			backSz = threeX
		}
		if maxBack := avail / 4; backSz > maxBack && maxBack >= 512 {
			backSz = maxBack
		}
	}
	backSz = align4(backSz)

	var swapSz uint64
	if o.WantSwap && o.RAMMiB > 0 && o.RAMMiB <= 256 {
		swapSz = o.SwapMiB
		if swapSz < 256 {
			swapSz = 256
		}
		if swapSz > 512 {
			swapSz = 512
		}
		swapSz = align4(swapSz)
	}

	// Убедимся, что на DATA останется минимум 256 МиБ.
	used := appsSz + backSz + swapSz
	if used+256 > avail {
		backSz = align4(min(backSz, 512))
		appsSz = align4(min(appsSz, 1024))
		used = appsSz + backSz + swapSz
	}

	add(RoleApps, "ext4", true, appsSz, false, "ext4 с журналом, noatime")
	add(RoleBackup, "ext4", true, backSz, false, "ext4 с журналом, noatime; НЕ шарить (токены/конфиги)")
	if swapSz > 0 {
		add(RoleSwap, "linux-swap", false, swapSz, false, "⚠️ ускоряет износ флешки; только при RAM ≤ 256 МБ")
	}

	rem := end - start
	if o.WantShare && rem >= 512 {
		shareFS := strings.ToLower(o.ShareFS)
		if shareFS != "exfat" {
			shareFS = "ext4"
		}
		shareSz := o.ShareMiB
		if shareSz == 0 || shareSz >= rem-256 {
			shareSz = align4(rem / 2)
		}
		note := "общий раздел для сервисов (SMB/FTP/торрент/DLNA/…); данные rtk сюда не кладутся"
		if shareFS == "exfat" {
			note = "exFAT (читается на Windows); " + note
		}
		add(RoleShare, shareFS, false, shareSz, false, note)
	}

	add(RoleData, "ext4", false, 0, true, "ext4 без журнала, noatime")
	return out
}

// LayoutText — план по-русски.
func LayoutText(plan []PartPlan) string {
	var b strings.Builder
	for _, p := range plan {
		fs := p.FS
		if fs == "ext4" {
			if p.Journal {
				fs = "ext4 (с журналом)"
			} else {
				fs = "ext4 (без журнала)"
			}
		}
		fmt.Fprintf(&b, "%d) %s — «%s», %s, ~%s", p.Num, RoleName(p.Role), p.Label, fs, Human(p.SizeBytes))
		if p.Note != "" {
			fmt.Fprintf(&b, "\n   %s", p.Note)
		}
		b.WriteByte('\n')
	}
	b.WriteString("Выравнивание: 4 МиБ (GPT). Рекомендуется монтирование с noatime.\n")
	return b.String()
}

var diskRe = regexp.MustCompile(`^sd[a-z]$`)

// DiskGuard проверяет, что диск можно готовить: только целый USB-диск sdX, на нём нет /opt и системных
// точек монтирования, размер известен. Возвращает диск.
func DiskGuard(name string) (Disk, error) {
	name = strings.TrimPrefix(name, "/dev/")
	if !diskRe.MatchString(name) {
		return Disk{}, fmt.Errorf("можно готовить только USB-диск целиком (sda, sdb…), получено %q", name)
	}
	var d Disk
	found := false
	for _, x := range Disks() {
		if x.Name == name {
			d, found = x, true
		}
	}
	if !found {
		return Disk{}, fmt.Errorf("диск %s не найден", name)
	}
	if d.SizeBytes == 0 {
		return Disk{}, fmt.Errorf("размер диска %s неизвестен", name)
	}
	ms, _ := Mounts()
	dev := "/dev/" + name
	for _, m := range ms {
		if m.Dev == dev || strings.HasPrefix(m.Dev, dev) && len(m.Dev) > len(dev) && m.Dev[len(dev)] >= '0' && m.Dev[len(dev)] <= '9' {
			switch {
			case m.Dir == "/opt" || strings.HasPrefix(m.Dir, "/opt/"):
				return d, fmt.Errorf("на %s работает Entware (/opt, %s) — этот диск трогать нельзя", name, m.Dir)
			case m.Dir == "/" || m.Dir == "/storage" || strings.HasPrefix(m.Dir, "/storage/"):
				return d, fmt.Errorf("%s используется системой (%s) — этот диск трогать нельзя", name, m.Dir)
			}
		}
	}
	if real, err := filepath.EvalSymlinks("/opt"); err == nil {
		for _, m := range ms {
			if m.Dir == real && strings.HasPrefix(m.Dev, dev) {
				return d, fmt.Errorf("на %s работает Entware (/opt) — этот диск трогать нельзя", name)
			}
		}
	}
	if strings.HasPrefix(optDevice(), dev) {
		return d, fmt.Errorf("на %s работает Entware (/opt) — этот диск трогать нельзя", name)
	}
	return d, nil
}

func optDevice() string {
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return "\x00"
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && f[1] == "/opt" {
			if r, err := filepath.EvalSymlinks(f[0]); err == nil {
				return r
			}
			return f[0]
		}
	}
	return "\x00"
}

// PrepareTools — программы, нужные мастеру.
var PrepareTools = []string{"parted", "mkfs.ext4", "blockdev"}

// MissingTools — каких программ из PrepareTools (плюс mkfs.exfat / mkswap при необходимости) нет.
func MissingTools(plan ...PartPlan) []string {
	need := append([]string(nil), PrepareTools...)
	seen := map[string]bool{"parted": true, "mkfs.ext4": true, "blockdev": true}
	for _, p := range plan {
		if p.FS == "exfat" && !seen["mkfs.exfat"] {
			need = append(need, "mkfs.exfat")
			seen["mkfs.exfat"] = true
		}
		if p.FS == "ntfs" && !seen["mkntfs"] {
			need = append(need, "mkntfs")
			seen["mkntfs"] = true
		}
		if p.FS == "linux-swap" && !seen["mkswap"] {
			need = append(need, "mkswap")
			seen["mkswap"] = true
		}
	}
	var bins []string
	for _, b := range need {
		if _, err := exec.LookPath(b); err != nil {
			bins = append(bins, b)
		}
	}
	return bins
}

// PrepareSteps — команды плана (для показа и выполнения).
func PrepareSteps(disk string, plan []PartPlan, _ bool) [][]string {
	dev := "/dev/" + disk
	steps := [][]string{
		{"parted", "-s", dev, "mklabel", "gpt"},
	}
	for _, p := range plan {
		endArg := "100%"
		if p.EndMiB != 0 {
			endArg = fmt.Sprintf("%dMiB", p.EndMiB)
		}
		partFS := "ext4"
		switch p.FS {
		case "exfat", "ntfs":
			partFS = "ntfs" // GPT Microsoft Basic Data (0700, msftdata)
		case "linux-swap":
			partFS = "linux-swap"
		}
		steps = append(steps, []string{"parted", "-s", "-a", "optimal", dev, "mkpart", p.Label, partFS, fmt.Sprintf("%dMiB", p.StartMiB), endArg})
	}
	steps = append(steps, []string{"blockdev", "--rereadpt", dev})
	for _, p := range plan {
		partDev := fmt.Sprintf("%s%d", dev, p.Num)
		switch p.FS {
		case "exfat":
			steps = append(steps, []string{"mkfs.exfat", "-L", p.Label, partDev})
		case "ntfs":
			steps = append(steps, NTFSArgs(partDev, p.Label))
		case "linux-swap":
			steps = append(steps, []string{"mkswap", "-L", p.Label, partDev})
		default:
			steps = append(steps, mkfsArgs(partDev, p.Label, p.Journal))
		}
	}
	return steps
}

// Prepare выполняет план с параметрами PlanOptions. dry=true — только печатает команды.
func Prepare(ctx context.Context, disk string, journal, dry bool, out io.Writer) error {
	return PrepareWithOptions(ctx, disk, PlanOptions{}, dry, out)
}

// PrepareWithOptions выполняет план по PlanOptions. Все проверки DiskGuard повторяются перед началом.
func PrepareWithOptions(ctx context.Context, disk string, opts PlanOptions, dry bool, out io.Writer) error {
	d, err := DiskGuard(disk)
	if err != nil {
		return err
	}
	opts.DiskBytes = d.SizeBytes
	plan := Plan(opts)
	if len(plan) == 0 {
		return fmt.Errorf("диск %s слишком мал", d.Name)
	}
	steps := PrepareSteps(d.Name, plan, true)
	if dry {
		fmt.Fprintf(out, "Пробный запуск: диск %s (%s, %s) НЕ изменяется.\nПлан:\n%sКоманды:\n", d.Name, d.Model, Human(d.SizeBytes), LayoutText(plan))
		for _, s := range steps {
			fmt.Fprintln(out, "  "+strings.Join(s, " "))
		}
		return nil
	}
	if miss := MissingTools(plan...); len(miss) > 0 {
		return fmt.Errorf("нет программ: %s — сначала установите их (rtk pkg ensure %s). Диск не тронут", strings.Join(miss, ", "), strings.Join(miss, " "))
	}
	total := len(steps) + 1
	stage(ctx, 1, total, "Отключение разделов…")
	// Сначала разделы (и из sysfs, и всё, что видно в /proc/mounts и /proc/swaps), затем сам диск —
	// только если он смонтирован напрямую (без таблицы разделов).
	diskDev := "/dev/" + d.Name
	for _, pd := range diskPartsInUse(d) {
		p := &PartInfo{Dev: pd, Mount: mountOf(pd)}
		if err := Release(ctx, p, out); err != nil {
			return fmt.Errorf("не удалось освободить %s, диск не тронут: %w", pd, err)
		}
	}
	if mountOf(diskDev) != nil || swapActive(diskDev) {
		if err := Release(ctx, &PartInfo{Dev: diskDev, Mount: mountOf(diskDev)}, out); err != nil {
			return fmt.Errorf("не удалось освободить %s, диск не тронут: %w", diskDev, err)
		}
	}
	if _, err := DiskGuard(disk); err != nil {
		return err
	}
	for i, s := range steps {
		stage(ctx, i+2, total, stepName(s))
		fmt.Fprintf(out, "▶ %s\n", strings.Join(s, " "))
		cmd := exec.CommandContext(ctx, s[0], s[1:]...)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", s[0], err)
		}
		if s[0] == "blockdev" && len(s) > 1 && s[1] == "--rereadpt" {
			waitPartNodes(d.Name, plan)
		}
		if isMkfs(s) {
			// KeeneticOS мог сам смонтировать новый раздел — иначе mkfs скажет «busy»
			pd := s[len(s)-1]
			if mountOf(pd) != nil || swapActive(pd) {
				if err := Release(ctx, &PartInfo{Dev: pd}, out); err != nil {
					return fmt.Errorf("%s занят перед форматированием: %w", pd, err)
				}
			}
		}
	}
	fmt.Fprintln(out, "Готово. Извлеките и снова вставьте накопитель (или перезагрузите роутер), чтобы KeeneticOS смонтировал разделы в /tmp/mnt/<метка>.")
	return nil
}

func prefixParts(d Disk) []string {
	var out []string
	for _, p := range d.Parts {
		out = append(out, "/dev/"+p)
	}
	return out
}

func mustMounts() []Mount { ms, _ := Mounts(); return ms }

// stepName — этап мастера по-русски.
func stepName(s []string) string {
	last := s[len(s)-1]
	switch {
	case s[0] == "parted" && len(s) > 3 && s[3] == "mklabel":
		return "Создание таблицы разделов (GPT)…"
	case s[0] == "parted":
		for i, x := range s {
			if x == "mkpart" && i+1 < len(s) {
				return "Создание раздела " + s[i+1] + "…"
			}
		}
	case s[0] == "blockdev":
		return "Перечитывание таблицы разделов…"
	case s[0] == "mkswap":
		return "Создание swap на " + strings.TrimPrefix(last, "/dev/") + "…"
	case s[0] == "mkfs.exfat":
		return "Форматирование exFAT " + strings.TrimPrefix(last, "/dev/") + "…"
	case s[0] == "mkfs.ext4":
		return "Форматирование ext4 " + strings.TrimPrefix(last, "/dev/") + "…"
	}
	return s[0] + "…"
}

// diskPartsInUse — разделы диска: из sysfs плюс любые разделы этого диска из /proc/mounts и /proc/swaps.
func diskPartsInUse(d Disk) []string {
	diskDev := "/dev/" + d.Name
	seen := map[string]bool{}
	var out []string
	add := func(dev string) {
		if isPartOf(dev, diskDev) && !seen[dev] {
			seen[dev] = true
			out = append(out, dev)
		}
	}
	for _, p := range prefixParts(d) {
		add(p)
	}
	if b, err := os.ReadFile(mountsPath); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 0 {
				add(f[0])
			}
		}
	}
	for dev := range swapUsage(procSwaps) {
		add(dev)
	}
	sort.Strings(out)
	return out
}

func isMkfs(s []string) bool {
	return len(s) > 1 && (strings.HasPrefix(s[0], "mkfs") || s[0] == "mkntfs" || s[0] == "mkswap")
}

// waitPartNodes ждёт до 5 с, пока появятся узлы новых разделов /dev/<disk>N.
func waitPartNodes(disk string, plan []PartPlan) {
	for i := 0; i < 25; i++ {
		all := true
		for _, p := range plan {
			if _, err := os.Stat(fmt.Sprintf("/dev/%s%d", disk, p.Num)); err != nil {
				all = false
			}
		}
		if all {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}
