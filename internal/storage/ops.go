package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/nightyshell/router-toolkit/internal/deps"
)

// Операции с одним разделом и диском целиком: отключить/подключить, swap вкл/выкл, форматирование одного
// раздела, смена метки, проверка ФС (только чтение), безопасное извлечение. Защиты одинаковые везде:
// только /dev/sdXN свежего списка, раздел/диск с Entware (/opt) и системные — отказ.

var (
	runCmd = func(ctx context.Context, out io.Writer, name string, args ...string) error {
		c := exec.CommandContext(ctx, name, args...)
		c.Stdout, c.Stderr = out, out
		return c.Run()
	}
	ensureBins = deps.EnsureBins
	sysUnmount = func(dir string) error { return syscall.Unmount(dir, 0) }
	sysMount   = func(dev, dir, fs string) error {
		return syscall.Mount(dev, dir, fs, syscall.MS_NOATIME, "")
	}
	sysSwapon  = func(dev string) error { return swapCall(syscall.SYS_SWAPON, dev) }
	sysSwapoff = func(dev string) error { return swapCall(syscall.SYS_SWAPOFF, dev) }
	sysSync    = syscall.Sync
	sleep      = time.Sleep
	writeFile  = os.WriteFile
	mkdirAll   = os.MkdirAll
	inventory  = Inventory
	mntRoot    = "/tmp/mnt"
)

func swapCall(nr uintptr, dev string) error {
	p, err := syscall.BytePtrFromString(dev)
	if err != nil {
		return err
	}
	if _, _, e := syscall.Syscall(nr, uintptr(unsafe.Pointer(p)), 0, 0); e != 0 {
		return e
	}
	return nil
}

var partDevRe = regexp.MustCompile(`^(?:/dev/)?(sd[a-z])([0-9]+)$`)

// Locate — раздел и его диск из свежего списка (stale — понятная ошибка «диск отключён»).
func Locate(part string) (PartView, DiskView, error) {
	m := partDevRe.FindStringSubmatch(part)
	if m == nil {
		return PartView{}, DiskView{}, fmt.Errorf("разрешены только разделы USB /dev/sdXN, получено %q", part)
	}
	for _, d := range inventory() {
		if d.Name != m[1] {
			continue
		}
		if p, ok := d.Part(m[1] + m[2]); ok {
			return p, d, nil
		}
	}
	return PartView{}, DiskView{}, fmt.Errorf("раздел %s не найден — накопитель отключён или переразмечен", m[1]+m[2])
}

func protectErr(p PartView) error {
	switch {
	case p.IsOpt:
		return fmt.Errorf("на %s работает Entware (/opt) — этот раздел трогать нельзя", p.Name)
	case p.System:
		return fmt.Errorf("%s используется системой — этот раздел трогать нельзя", p.Name)
	}
	return nil
}

// Unmount — безопасно отключить раздел: sync, swapoff (если swap), umount с повторами.
func Unmount(ctx context.Context, part string, out io.Writer) error {
	p, _, err := Locate(part)
	if err != nil {
		return err
	}
	if err := protectErr(p); err != nil {
		return err
	}
	stage(ctx, 1, 1, "Сброс буферов (sync) и отключение "+p.Name+"…")
	return release(ctx, p, out)
}

func release(ctx context.Context, p PartView, out io.Writer) error {
	markOp()
	defer markOp()
	sysSync()
	if p.Swap {
		if err := sysSwapoff(p.Dev); err != nil {
			return fmt.Errorf("swapoff %s: %v", p.Dev, err)
		}
		fmt.Fprintf(out, "⚡ swap на %s выключен\n", p.Name)
	}
	if p.Mount == nil {
		return nil
	}
	var err error
	for i := 0; i < 3; i++ {
		if err = sysUnmount(p.Mount.Dir); err == nil {
			fmt.Fprintf(out, "⏏️ %s отключён (%s)\n", p.Name, p.Mount.Dir)
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) {
			break
		}
		if i == 0 { // просим KeeneticOS отпустить том (сервисы SMB/FTP/DLNA держат его открытым)
			if uuid := blkidUUID(p.Dev); uuid != "" {
				_ = runCmd(ctx, io.Discard, "ndmc", "-c", "no system mount "+uuid+":/")
			}
		}
		sysSync()
		sleep(time.Second)
	}
	if errors.Is(err, syscall.EBUSY) {
		return fmt.Errorf("%s занят: его держит программа или общий доступ (SMB/FTP/DLNA/торрент). Отключите их для этого тома и повторите", p.Name)
	}
	return fmt.Errorf("не удалось отключить %s: %v", p.Name, err)
}

// MountPart — подключить раздел в /tmp/mnt/<метка или имя> с noatime.
func MountPart(ctx context.Context, part string, out io.Writer) (string, error) {
	markOp()
	p, _, err := Locate(part)
	if err != nil {
		return "", err
	}
	if p.Mounted() {
		return p.Mount.Dir, nil
	}
	fs := p.FS
	switch fs {
	case "ext4", "ext3", "ext2", "vfat", "exfat":
	case "swap":
		return "", fmt.Errorf("%s — раздел подкачки: его включают кнопкой «⚡ Включить swap»", p.Name)
	case "":
		return "", fmt.Errorf("на %s не найдена файловая система — сначала отформатируйте раздел", p.Name)
	default:
		return "", fmt.Errorf("%s (%s) подключите в веб-интерфейсе роутера", p.Name, fs)
	}
	name := p.Label
	if !labelRe.MatchString(name) {
		name = p.Name
	}
	dir := filepath.Join(mntRoot, name)
	if err := mkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	stage(ctx, 1, 1, "Подключение "+p.Name+"…")
	if err := sysMount(p.Dev, dir, fs); err != nil {
		if errors.Is(err, syscall.ENODEV) {
			return "", fmt.Errorf("ядро роутера не поддерживает %s — подключите в веб-интерфейсе или переформатируйте в ext4", fs)
		}
		return "", fmt.Errorf("не удалось подключить %s: %v", p.Name, err)
	}
	fmt.Fprintf(out, "✅ %s подключён в %s\n", p.Name, dir)
	return dir, nil
}

// Swap — включить/выключить подкачку на разделе swap.
func Swap(ctx context.Context, part string, on bool, out io.Writer) error {
	p, _, err := Locate(part)
	if err != nil {
		return err
	}
	if p.FS != "swap" {
		return fmt.Errorf("%s — не раздел подкачки", p.Name)
	}
	if on == p.Swap {
		return nil
	}
	stage(ctx, 1, 1, map[bool]string{true: "Включение swap…", false: "Выключение swap (выгрузка в память)…"}[on])
	if on {
		if err := sysSwapon(p.Dev); err != nil {
			return fmt.Errorf("swapon %s: %v", p.Dev, err)
		}
		fmt.Fprintf(out, "⚡ swap на %s включён\n", p.Name)
		return nil
	}
	if err := sysSwapoff(p.Dev); err != nil {
		return fmt.Errorf("swapoff %s: %v (не хватает памяти, чтобы выгрузить swap?)", p.Dev, err)
	}
	fmt.Fprintf(out, "⚡ swap на %s выключен\n", p.Name)
	return nil
}

// Форматы одного раздела.
const (
	FmtExt4  = "e4"
	FmtExfat = "ex"
	FmtNTFS  = "nt"
	FmtSwap  = "sw"
)

var labelRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,15}$`)

// FormatTools — программы для формата.
func FormatTools(f string) []string {
	switch f {
	case FmtExfat:
		return []string{"mkfs.exfat"}
	case FmtNTFS:
		return []string{"mkntfs"}
	case FmtSwap:
		return []string{"mkswap"}
	}
	return []string{"mkfs.ext4"}
}

// FormatArgs — команда форматирования (ext4 — совместимые со старыми ядрами опции; DATA/SHARE — без журнала).
func FormatArgs(dev, f, label string) []string {
	switch f {
	case FmtExfat:
		return []string{"mkfs.exfat", "-L", label, dev}
	case FmtNTFS:
		return NTFSArgs(dev, label)
	case FmtSwap:
		return []string{"mkswap", "-L", label, dev}
	}
	u := UseOf(label, "ext4")
	return mkfsArgs(dev, label, u != UseData)
}

// FormatPart — стереть и отформатировать ОДИН раздел. Отказ: /opt, система, весь диск с Entware.
func FormatPart(ctx context.Context, part, f, label string, out io.Writer) error {
	if f != FmtExt4 && f != FmtExfat && f != FmtSwap && f != FmtNTFS {
		return fmt.Errorf("неизвестный формат %q", f)
	}
	if !labelRe.MatchString(label) {
		return fmt.Errorf("метка — до 15 латинских букв/цифр/_-, получено %q", label)
	}
	p, d, err := Locate(part)
	if err != nil {
		return err
	}
	if err := protectErr(p); err != nil {
		return err
	}
	if d.HostsOpt {
		return fmt.Errorf("на диске %s работает Entware (/opt) — форматировать его разделы нельзя", d.Name)
	}
	stage(ctx, 1, 3, "Проверка программ ("+strings.Join(FormatTools(f), ", ")+")…")
	if err := ensureBins(ctx, out, FormatTools(f)...); err != nil {
		return err
	}
	stage(ctx, 2, 3, "Отключение "+p.Name+"…")
	if err := release(ctx, p, out); err != nil {
		return fmt.Errorf("%w. Раздел не тронут", err)
	}
	if p2, _, err := Locate(part); err != nil || p2.Mounted() || p2.Swap || p2.Protected() {
		return fmt.Errorf("%s снова занят или изменился — раздел не тронут", p.Name)
	}
	a := FormatArgs(p.Dev, f, label)
	stage(ctx, 3, 3, "Форматирование "+fmtName(f)+"…")
	fmt.Fprintf(out, "▶ %s\n", strings.Join(a, " "))
	if err := runCmd(ctx, out, a[0], a[1:]...); err != nil {
		return fmt.Errorf("%s: %v", a[0], err)
	}
	sysSync()
	fmt.Fprintf(out, "✅ %s отформатирован: %s, метка %s\n", p.Name, fmtName(f), label)
	return nil
}

func fmtName(f string) string {
	return map[string]string{FmtExt4: "ext4", FmtExfat: "exFAT", FmtSwap: "swap"}[f]
}

// RelabelArgs — команда смены метки (ext*: tune2fs -L, swap: swaplabel -L, exFAT: exfatlabel).
func RelabelArgs(p PartView, label string) ([]string, error) {
	switch {
	case strings.HasPrefix(p.FS, "ext"):
		return []string{"tune2fs", "-L", label, p.Dev}, nil
	case p.FS == "swap":
		return []string{"swaplabel", "-L", label, p.Dev}, nil
	}
	return nil, fmt.Errorf("метку %s (%s) меняет только форматирование", p.Name, p.FS)
}

// Relabel — сменить метку без потери данных (раздел отключается: KeeneticOS подключит его под новым именем).
func Relabel(ctx context.Context, part, label string, out io.Writer) error {
	if !labelRe.MatchString(label) {
		return fmt.Errorf("метка — до 15 латинских букв/цифр/_-, получено %q", label)
	}
	p, _, err := Locate(part)
	if err != nil {
		return err
	}
	if err := protectErr(p); err != nil {
		return err
	}
	a, err := RelabelArgs(p, label)
	if err != nil {
		return err
	}
	if err := ensureBins(ctx, out, a[0]); err != nil {
		return err
	}
	if err := release(ctx, p, out); err != nil {
		return err
	}
	if err := runCmd(ctx, out, a[0], a[1:]...); err != nil {
		return fmt.Errorf("%s: %v", a[0], err)
	}
	fmt.Fprintf(out, "🏷 Метка %s: %s\n", p.Name, label)
	return nil
}

// CheckFS — проверка ext2/3/4 без изменений (e2fsck -n).
func CheckFS(ctx context.Context, part string, out io.Writer) error {
	p, _, err := Locate(part)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(p.FS, "ext") {
		return fmt.Errorf("проверка доступна только для ext2/3/4, у %s — %s", p.Name, orDash(p.FS))
	}
	if p.Mounted() {
		fmt.Fprintln(out, "ℹ️ Раздел подключён: проверка только читает, но результат может быть неточным.")
	}
	if err := ensureBins(ctx, out, "e2fsck"); err != nil {
		return err
	}
	stage(ctx, 1, 1, "Проверка ФС (e2fsck -n)…")
	err = runCmd(ctx, out, "e2fsck", "-n", "-f", p.Dev)
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 4 {
		return fmt.Errorf("найдены ошибки ФС — нужна починка (e2fsck -p на отключённом разделе)")
	}
	return err
}

// Eject — безопасно извлечь диск: sync, swapoff, отключить разделы, отключить устройство в ядре.
func Eject(ctx context.Context, disk string, out io.Writer) error {
	disk = strings.TrimPrefix(disk, "/dev/")
	if !diskNameRe.MatchString(disk) {
		return fmt.Errorf("можно извлечь только USB-диск целиком (sda, sdb…), получено %q", disk)
	}
	var d DiskView
	found := false
	for _, x := range inventory() {
		if x.Name == disk {
			d, found = x, true
		}
	}
	if !found {
		return fmt.Errorf("диск %s не найден — уже извлечён?", disk)
	}
	if d.HostsOpt {
		return fmt.Errorf("на %s работает Entware (/opt) — извлекать этот диск нельзя", disk)
	}
	if d.System {
		return fmt.Errorf("%s используется системой — извлекать нельзя", disk)
	}
	stage(ctx, 1, 3, "Отключение разделов…")
	for _, p := range d.Parts {
		if err := release(ctx, p, out); err != nil {
			return err
		}
	}
	stage(ctx, 2, 3, "Сброс буферов (sync)…")
	sysSync()
	stage(ctx, 3, 3, "Отключение устройства…")
	if err := writeFile(filepath.Join(sysBlock, disk, "device/delete"), []byte("1"), 0o200); err != nil {
		fmt.Fprintf(out, "ℹ️ Разделы отключены; отключить устройство в ядре не удалось (%v) — можно вынимать.\n", err)
		return nil
	}
	fmt.Fprintf(out, "✅ %s можно вынимать.\n", disk)
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// NTFSArgs — быстрое форматирование NTFS (mkntfs из Entware-пакета ntfs-3g-utils).
func NTFSArgs(dev, label string) []string { return []string{"mkntfs", "-Q", "-F", "-L", label, dev} }
