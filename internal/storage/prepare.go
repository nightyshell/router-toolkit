package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Мастер подготовки USB-накопителя: новая таблица разделов GPT, разделы по правилу размера, ext4
// (те же параметры, что у мастера «исправить флешку» — mkfsArgs). Строится поверх существующего модуля:
// освобождение разделов — Release, форматирование — mkfsArgs, проверки журнала ядра — ScanKernelLog.

// Роли разделов. Метки латиницей: KeeneticOS монтирует том в /tmp/mnt/<метка>.
const (
	RoleUtil   = "util"   // дополнительные утилиты (z2k, nfqws2, awg-manager, …)
	RoleData   = "data"   // данные
	RoleMedia  = "media"  // медиа/архивы (большие диски)
	RoleBackup = "backup" // резервные копии Entware
)

var roleLabel = map[string]string{RoleUtil: "RTKUTIL", RoleData: "RTKDATA", RoleMedia: "RTKMEDIA", RoleBackup: "RTKBACK"}
var roleName = map[string]string{RoleUtil: "утилиты", RoleData: "данные", RoleMedia: "медиа", RoleBackup: "резервные копии"}

// RoleLabel — метка раздела для роли.
func RoleLabel(role string) string { return roleLabel[role] }

// RoleName — название роли по-русски.
func RoleName(role string) string { return roleName[role] }

// PartPlan — один раздел плана.
type PartPlan struct {
	Num       int
	Role      string
	Label     string
	StartMiB  uint64
	EndMiB    uint64 // 0 — до конца диска
	SizeBytes uint64
}

const mib = uint64(1 << 20)

// PlanLayout — правило деления (десятичные МБ/ГБ, как на упаковке накопителя):
//
//	до 512 МБ включительно — 1 раздел: утилиты;
//	больше 512 МБ до 2 ГБ включительно — 2: утилиты + резервные копии;
//	больше 2 ГБ до 32 ГБ включительно — 3: утилиты + данные + резервные копии;
//	больше 32 ГБ — 4: утилиты + данные + медиа + резервные копии.
//
// Раздел утилит: весь диск (1 раздел); иначе 512 МиБ на дисках до 4 ГБ и 1 ГиБ на больших.
// Раздел резервных копий (последний): 25 % диска, но не меньше 256 МиБ и не больше 4 ГиБ.
// Раздел медиа (4 раздела): половина того, что осталось после утилит и копий.
func PlanLayout(diskBytes uint64) []PartPlan {
	const (
		mb512 = 512 * 1000 * 1000
		gb2   = 2 * 1000 * 1000 * 1000
		gb4   = 4 * 1000 * 1000 * 1000
		gb32  = 32 * 1000 * 1000 * 1000
	)
	totalMiB := diskBytes / mib
	if totalMiB < 20 {
		return nil
	}
	end := totalMiB - 1 // запас под резервную копию GPT в конце
	var roles []string
	switch {
	case diskBytes <= mb512:
		roles = []string{RoleUtil}
	case diskBytes <= gb2:
		roles = []string{RoleUtil, RoleBackup}
	case diskBytes <= gb32:
		roles = []string{RoleUtil, RoleData, RoleBackup}
	default:
		roles = []string{RoleUtil, RoleData, RoleMedia, RoleBackup}
	}
	var sizes = map[string]uint64{}
	if len(roles) > 1 {
		util := uint64(512)
		if diskBytes > gb4 {
			util = 1024
		}
		back := diskBytes / 4 / mib
		if back < 256 {
			back = 256
		}
		if back > 4096 {
			back = 4096
		}
		sizes[RoleUtil], sizes[RoleBackup] = util, back
		rest := end - 1 - util - back
		if len(roles) == 4 {
			sizes[RoleMedia] = rest / 2
			sizes[RoleData] = rest - rest/2
		} else if len(roles) == 3 {
			sizes[RoleData] = rest
		} else {
			sizes[RoleBackup] = end - 1 - util
		}
	}
	var out []PartPlan
	start := uint64(1)
	for i, r := range roles {
		p := PartPlan{Num: i + 1, Role: r, Label: roleLabel[r], StartMiB: start}
		if i == len(roles)-1 {
			if len(roles) == 1 {
				p.EndMiB = 0
				p.SizeBytes = (end - start) * mib
			} else {
				p.EndMiB = end
				p.SizeBytes = (end - start) * mib
			}
		} else {
			p.EndMiB = start + sizes[r]
			p.SizeBytes = sizes[r] * mib
			start = p.EndMiB
		}
		out = append(out, p)
	}
	return out
}

// LayoutText — план по-русски.
func LayoutText(plan []PartPlan) string {
	var b strings.Builder
	for _, p := range plan {
		fmt.Fprintf(&b, "%d) %s — раздел «%s», около %s\n", p.Num, RoleName(p.Role), p.Label, Human(p.SizeBytes))
	}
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
	// /opt может быть bind-монтированием или симлинком: сравниваем устройство.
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

// MissingTools — каких программ из PrepareTools нет, и какие пакеты их дают.
func MissingTools() []string {
	var bins []string
	for _, b := range PrepareTools {
		if _, err := exec.LookPath(b); err != nil {
			bins = append(bins, b)
		}
	}
	return bins
}

// PrepareSteps — команды плана (для показа и выполнения). journal=true — ext4 с журналом.
func PrepareSteps(disk string, plan []PartPlan, journal bool) [][]string {
	dev := "/dev/" + disk
	steps := [][]string{
		{"parted", "-s", dev, "mklabel", "gpt"},
	}
	for _, p := range plan {
		endArg := "100%"
		if p.EndMiB != 0 {
			endArg = fmt.Sprintf("%dMiB", p.EndMiB)
		}
		steps = append(steps, []string{"parted", "-s", "-a", "optimal", dev, "mkpart", p.Label, "ext4", fmt.Sprintf("%dMiB", p.StartMiB), endArg})
	}
	steps = append(steps, []string{"blockdev", "--rereadpt", dev})
	for _, p := range plan {
		steps = append(steps, mkfsArgs(fmt.Sprintf("%s%d", dev, p.Num), p.Label, journal))
	}
	return steps
}

// Prepare выполняет план. dry=true — только печатает команды. Все проверки DiskGuard повторяются перед началом.
func Prepare(ctx context.Context, disk string, journal, dry bool, out io.Writer) error {
	d, err := DiskGuard(disk)
	if err != nil {
		return err
	}
	plan := PlanLayout(d.SizeBytes)
	if len(plan) == 0 {
		return fmt.Errorf("диск %s слишком мал", d.Name)
	}
	steps := PrepareSteps(d.Name, plan, journal)
	if dry {
		fmt.Fprintf(out, "Пробный запуск: диск %s (%s, %s) НЕ изменяется. Было бы выполнено:\n", d.Name, d.Model, Human(d.SizeBytes))
		for _, s := range steps {
			fmt.Fprintln(out, "  "+strings.Join(s, " "))
		}
		return nil
	}
	if miss := MissingTools(); len(miss) > 0 {
		return fmt.Errorf("нет программ: %s — сначала установите их (rtk storage prepare-tools). Диск не тронут", strings.Join(miss, ", "))
	}
	// Освобождаем все разделы диска (swapoff, NDMS, umount с повторами).
	parts := append([]string{"/dev/" + d.Name}, prefixParts(d)...)
	for _, pd := range parts {
		if !IsMounted(pd) && pd == "/dev/"+d.Name {
			continue
		}
		p := &PartInfo{Dev: pd}
		for _, m := range mustMounts() {
			if m.Dev == pd {
				mm := m
				p.Mount = &mm
			}
		}
		if err := Release(ctx, p, out); err != nil {
			return fmt.Errorf("не удалось освободить %s, диск не тронут: %w", pd, err)
		}
	}
	if _, err := DiskGuard(disk); err != nil {
		return err
	}
	for _, s := range steps {
		fmt.Fprintf(out, "▶ %s\n", strings.Join(s, " "))
		cmd := exec.CommandContext(ctx, s[0], s[1:]...)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", s[0], err)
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
