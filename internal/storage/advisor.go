package storage

import (
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/deps"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Step — одна команда плана. Планы показываются пользователю целиком
// ДО выполнения (прозрачность: «вот какие команды я запущу»).
type Step struct {
	Desc string
	Cmd  []string
	// NeedUnmounted: шаг выполняется только на отмонтированном разделе.
	NeedUnmounted bool
}

// Option — вариант «чтобы стало лучше, сделай так».
type Option struct {
	ID          string
	Label       string
	Why         string
	Destructive bool // стирает данные => Confirm с вводом имени устройства
	Steps       []Step
	Internal    func(ctx context.Context, out io.Writer) error // действие без внешних команд
}

// Профили форматирования. Опции ^metadata_csum,^64bit,^orphan_file, -b 4096, -m 0
// и выбор «с журналом / без журнала» взяты из Flashkeen 1.9.8.1 (см. docs/STORAGE.md);
// там же — предупреждение, что без журнала выше риск потерь при пропадании питания.
func mkfsArgs(dev, label string, journal bool) []string {
	feat := "^metadata_csum,^64bit,^orphan_file"
	if !journal {
		feat += ",^has_journal"
	}
	return []string{"mkfs.ext4", "-F", "-b", "4096", "-m", "0", "-O", feat, "-L", label, dev}
}

// Advise строит варианты по находкам. Порядок = рекомендуемый.
func Advise(p *PartInfo, kmsg []Finding) []Option {
	has := map[string]bool{}
	for _, f := range append(append([]Finding{}, p.Findings...), kmsg...) {
		has[f.Code] = true
	}
	var o []Option
	label := "ENTWARE"
	if p.SB != nil && p.SB.Label != "" {
		label = p.SB.Label
	}
	mp := ""
	if p.Mount != nil {
		mp = p.Mount.Dir
	}

	if mp != "" {
		o = append(o, Option{ID: "rwtest", Label: "Тест записи/чтения (64 МБ)",
			Why: "безопасно: пишет и читает временный файл, сверяет контрольную сумму, меряет скорость",
			Internal: func(ctx context.Context, out io.Writer) error {
				fmt.Fprintln(out, RWTest(mp, 64))
				return nil
			}})
	}
	if p.SB != nil && (has["fs_errors"] || has["ext4_error"] || has["remount_ro"] || has["io_error"] || has["jbd2_error"]) {
		o = append(o, Option{ID: "fsck", Label: "Проверить и исправить ФС (e2fsck -f -y)",
			Why:   "раздел будет временно отключён; данные сохраняются, повреждённые файлы могут попасть в lost+found",
			Steps: []Step{{Desc: "полная проверка с исправлением", Cmd: []string{"e2fsck", "-f", "-y", "-C", "0", p.Dev}, NeedUnmounted: true}}})
	}
	if p.SB != nil {
		o = append(o, Option{ID: "fsck_ro", Label: "Проверка без изменений (e2fsck -n)",
			Why:   "только отчёт, ничего не меняет; раздел нужно отключить",
			Steps: []Step{{Desc: "проверка только на чтение", Cmd: []string{"e2fsck", "-f", "-n", p.Dev}, NeedUnmounted: true}}})
	}
	if p.SB != nil && has["errors_behavior"] {
		o = append(o, Option{ID: "errors_ro", Label: "При ошибках ФС — «только чтение»",
			Why:   "tune2fs -e remount-ro: при сбое ядро перестанет писать и не размножит повреждения; данные не трогает, работает на смонтированном разделе",
			Steps: []Step{{Desc: "поведение при ошибках", Cmd: []string{"tune2fs", "-e", "remount-ro", p.Dev}}}})
	}
	if p.SB != nil && has["atime"] && mp != "" {
		o = append(o, Option{ID: "noatime", Label: "Не писать время доступа (noatime)",
			Why: "меньше записей на флешку. Сразу — перемонтированием, на будущее — в суперблок (tune2fs позволяет записать только одну опцию)",
			Steps: []Step{
				{Desc: "перемонтировать сейчас", Cmd: []string{"mount", "-o", "remount,noatime", mp}},
				{Desc: "сохранить в суперблок", Cmd: []string{"tune2fs", "-E", "mount_opts=noatime", p.Dev}},
			}})
	}
	if p.SB != nil && p.SB.HasJournal() && !has["io_error"] {
		o = append(o, Option{ID: "journal_off", Label: "Выключить журнал (меньше износ)",
			Why: "меньше записей, но при внезапном отключении питания выше риск повреждений. Нужна проверка и отключение раздела",
			Steps: []Step{
				{Desc: "проверка перед изменением", Cmd: []string{"e2fsck", "-f", "-y", p.Dev}, NeedUnmounted: true},
				{Desc: "убрать журнал", Cmd: []string{"tune2fs", "-O", "^has_journal", p.Dev}, NeedUnmounted: true},
			}})
	}
	if p.SB != nil && !p.SB.HasJournal() && (has["io_error"] || has["usb_disconnect"] || has["fs_errors"]) {
		o = append(o, Option{ID: "journal_on", Label: "Включить журнал (устойчивость к сбоям)",
			Why: "при отключениях питания/USB журнал уменьшает шанс повреждения ФС ценой большего числа записей",
			Steps: []Step{
				{Desc: "проверка перед изменением", Cmd: []string{"e2fsck", "-f", "-y", p.Dev}, NeedUnmounted: true},
				{Desc: "добавить журнал", Cmd: []string{"tune2fs", "-O", "has_journal", p.Dev}, NeedUnmounted: true},
			}})
	}
	if has["new_features"] || has["not_ext"] || has["misaligned"] || has["fs_errors"] {
		disk := "/dev/" + p.Disk
		for _, j := range []bool{true, false} {
			id, lbl, why := "reformat_j", "Переразметить и отформатировать: ext4 с журналом", "надёжнее при сбоях питания"
			if !j {
				id, lbl, why = "reformat_nj", "Переразметить и отформатировать: ext4 без журнала", "меньше износ флешки, но выше риск при сбоях питания"
			}
			o = append(o, Option{ID: id, Label: lbl, Destructive: true,
				Why: "ВСЕ ДАННЫЕ НА " + disk + " БУДУТ УДАЛЕНЫ. Один раздел с выравниванием 1 МиБ, совместимые с ядром роутера опции ext4; " + why,
				Steps: []Step{
					{Desc: "новая таблица разделов GPT", Cmd: []string{"parted", "-s", disk, "mklabel", "gpt"}, NeedUnmounted: true},
					{Desc: "раздел от 1 МиБ до конца", Cmd: []string{"parted", "-s", "-a", "optimal", disk, "mkpart", "primary", "ext4", "1MiB", "100%"}, NeedUnmounted: true},
					{Desc: "форматирование", Cmd: mkfsArgs(disk+"1", label, j), NeedUnmounted: true},
					{Desc: "при ошибке — только чтение", Cmd: []string{"tune2fs", "-e", "remount-ro", disk + "1"}, NeedUnmounted: true},
				}})
		}
	}
	return o
}

// Advice — советы без автоматического действия (питание и т.п.).
func Advice(kmsg []Finding) []string {
	var a []string
	for _, f := range kmsg {
		switch f.Code {
		case "usb_reset", "overcurrent", "usb_disconnect":
			a = append(a, "Похоже на проблемы питания/контакта USB: попробуйте другой порт/короткий кабель, хаб с отдельным питанием, флешку другого производителя. Для Cudy WBR3000UAX S00 ток USB по гайду project-athens можно поднять до 2 А заменой R304 на 2,7 кОм (аппаратная доработка — на ваш риск).")
		}
	}
	return a
}

// Run выполняет вариант: для шагов NeedUnmounted раздел сначала освобождается.
// Раздел с /opt (работающий Entware) освобождать нельзя — такие шаги отклоняются.
func Run(ctx context.Context, p *PartInfo, opt Option, out io.Writer) error {
	if opt.Internal != nil {
		return opt.Internal(ctx, out)
	}
	// Нужные программы проверяем и при необходимости ставим ДО первого шага: после Release накопитель уже
	// отмонтирован, и останавливаться на «нет parted» посреди плана нельзя.
	var bins []string
	for _, s := range opt.Steps {
		bins = append(bins, s.Cmd[0])
	}
	needs, _ := deps.ForBins(bins...)
	if err := deps.Ensure(ctx, out, needs...); err != nil {
		return fmt.Errorf("не хватает программ для этого действия, накопитель не тронут: %w", err)
	}
	unmounted := false
	for _, s := range opt.Steps {
		if s.NeedUnmounted && !unmounted {
			if p.IsOpt {
				return fmt.Errorf("на %s работает Entware (/opt): отключить его из самого Entware нельзя. Варианты: подключить флешку к другому роутеру/ПК с Linux или перенести Entware на другой накопитель", p.Dev)
			}
			if err := Release(ctx, p, out); err != nil {
				return err
			}
			unmounted = true
		}
		fmt.Fprintf(out, "▶ %s: %s\n", s.Desc, strings.Join(s.Cmd, " "))
		if _, err := exec.LookPath(s.Cmd[0]); err != nil {
			return fmt.Errorf("нет %s: установите пакет Entware, который его даёт (rtk pkg ensure %s)", s.Cmd[0], s.Cmd[0])
		}
		cmd := exec.CommandContext(ctx, s.Cmd[0], s.Cmd[1:]...)
		cmd.Stdout, cmd.Stderr = out, out
		err := cmd.Run()
		// e2fsck: 1 = ошибки исправлены, это успех (как и учитывает Flashkeen).
		if ee, ok := err.(*exec.ExitError); ok && s.Cmd[0] == "e2fsck" && ee.ExitCode() == 1 {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", s.Desc, err)
		}
	}
	if unmounted {
		fmt.Fprintln(out, "Готово. Переподключите накопитель (или перезагрузите роутер), чтобы NDMS смонтировал его заново.")
	}
	return nil
}

// Release освобождает раздел: swapoff, просьба к NDMS отпустить том,
// обычный umount с повторами (без lazy — иначе e2fsck видит «in use», как отмечено во Flashkeen).
func runTO(ctx context.Context, d time.Duration, name string, args ...string) {
	c, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	_ = exec.CommandContext(c, name, args...).Run()
}

func Release(ctx context.Context, p *PartInfo, out io.Writer) error {
	markOp()
	defer markOp()
	// swap: выключить и убедиться, что он действительно выключен
	if swapActive(p.Dev) {
		err := sysSwapoff(p.Dev)
		if err != nil || swapActive(p.Dev) {
			runTO(ctx, 15*time.Second, "swapoff", p.Dev)
		}
		if swapActive(p.Dev) {
			return fmt.Errorf("не удалось выключить swap на %s: %v (не хватает памяти, чтобы выгрузить swap?)", p.Dev, err)
		}
		fmt.Fprintf(out, "⚡ swap на %s выключен\n", p.Dev)
	}
	mnt := p.Mount
	if mnt == nil {
		mnt = mountOf(p.Dev)
	}
	if mnt == nil && !IsMounted(p.Dev) {
		return nil
	}
	if uuid := blkidUUID(p.Dev); uuid != "" {
		// Формат "no system mount <UUID>:/" взят из Flashkeen (для swap-раздела); TODO проверить на USB-томе.
		runTO(ctx, 15*time.Second, "ndmc", "-c", "no system mount "+uuid+":/")
	}
	for i := 0; i < 10; i++ {
		if !IsMounted(p.Dev) {
			if mnt != nil {
				fmt.Fprintf(out, "⏏️ %s отключён (%s)\n", p.Dev, mnt.Dir)
			}
			return nil
		}
		if mnt == nil {
			mnt = mountOf(p.Dev)
		}
		if mnt != nil {
			if err := sysUnmount(mnt.Dir); err != nil && i == 0 {
				fmt.Fprintf(out, "umount %s: %v — повтор\n", mnt.Dir, err)
			}
		}
		sysSync()
		time.Sleep(time.Second)
	}
	return fmt.Errorf("%s занят: отключите в веб-интерфейсе общий доступ (SMB/FTP/DLNA/торрент) для этого тома и повторите", p.Dev)
}

func blkidUUID(dev string) string {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, "blkid", "-s", "UUID", "-o", "value", dev).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
