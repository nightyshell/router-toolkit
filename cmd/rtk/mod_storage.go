//go:build !no_storage

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

type storageMod struct{}

func init() { core.Register(storageMod{}) }

func (storageMod) Name() string                           { return "storage" }
func (storageMod) Start(context.Context, *core.Env) error { return nil }

func (storageMod) Commands() []core.Command {
	return []core.Command{
		{Name: "list", Label: "Диски и свободное место", Help: "диски, разделы, свободное место", TG: true, Menu: menu.Storage, Run: cmdStorageList},
		{Name: "space", Label: "Место на /opt и размеры", Help: "свободное место /opt, размеры rtk и утилит, USB-порты", TG: true, Menu: menu.Storage, Run: cmdStorageSpace},
		{Name: "prepare", Label: "Мастер: разметить USB", Help: "разметка USB по назначению (RTK / APPS+DATA / APPS+BACKUP+DATA + SHARE/SWAP)", TG: true, Admin: true, Menu: menu.Storage, Run: cmdStoragePrepare},
		{Name: "services", Label: "Сервисы на USB-разделе", Help: "SMB/FTP/торрент/DLNA/WebDAV/Time Machine: встроенные компоненты vs Entware", TG: true, Menu: menu.Storage, Run: cmdStorageServices},
		{Name: "diag", Label: "Проверить флешку", Help: "диагностика флешки: ФС, журнал ядра, выравнивание, USB", TG: true, Menu: menu.Storage, Run: cmdStorageDiag},
		{Name: "doctor", Label: "Мастер: исправить флешку", Help: "мастер: что вижу → варианты → выполнить (с подтверждением)", TG: true, Menu: menu.Storage, Run: cmdStorageDoctor},
		{Name: "disks", Help: "USB-диски и их разделы: ФС, метка, место, подключение, swap, роль", Run: cmdStorageDisks},
		{Name: "umount", Help: "безопасно отключить раздел: umount sda1", Admin: true, Run: partCmd(func(ctx context.Context, env *core.Env, p string) error { return storage.Unmount(ctx, p, env.Out) })},
		{Name: "mount", Help: "подключить раздел в /tmp/mnt по метке: mount sda1", Admin: true, Run: partCmd(func(ctx context.Context, env *core.Env, p string) error {
			_, err := storage.MountPart(ctx, p, env.Out)
			return err
		})},
		{Name: "swapon", Help: "включить swap на разделе: swapon sda2", Admin: true, Run: partCmd(func(ctx context.Context, env *core.Env, p string) error { return storage.Swap(ctx, p, true, env.Out) })},
		{Name: "swapoff", Help: "выключить swap на разделе: swapoff sda2", Admin: true, Run: partCmd(func(ctx context.Context, env *core.Env, p string) error { return storage.Swap(ctx, p, false, env.Out) })},
		{Name: "fsck", Help: "проверить ext4 без изменений (e2fsck -n): fsck sda1", Run: partCmd(func(ctx context.Context, env *core.Env, p string) error { return storage.CheckFS(ctx, p, env.Out) })},
		{Name: "eject", Help: "безопасно извлечь диск: eject sda", Admin: true, Run: cmdStorageEject},
		{Name: "format", Help: "стереть и отформатировать ОДИН раздел: format sda1 ext4|exfat|swap МЕТКА", Admin: true, Run: cmdStorageFormat},
		{Name: "label", Help: "сменить метку ext4/swap без потери данных: label sda1 МЕТКА", Admin: true, Run: cmdStorageLabel},
		{Name: "test", Help: "тест записи/чтения: test <точка монтирования> [МБ]", TG: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			if len(a) == 0 {
				return errors.New("укажите каталог на флешке")
			}
			mb := 64
			if len(a) > 1 {
				fmt.Sscan(a[1], &mb)
			}
			fmt.Fprintln(env.Out, storage.RWTest(a[0], mb))
			return nil
		}},
	}
}

func cmdStorageList(ctx context.Context, env *core.Env, _ []string) error {
	ms, err := storage.Mounts()
	if err != nil {
		return err
	}
	for _, m := range ms {
		fmt.Fprintf(env.Out, "%-16s %-28s %-6s свободно %s из %s\n", m.Dev, m.Dir, m.FS, storage.Human(m.Avail), storage.Human(m.Total))
	}
	for _, d := range storage.Disks() {
		fmt.Fprintf(env.Out, "диск %s %s %s разделы %v\n", d.Name, storage.Human(d.SizeBytes), d.Model, d.Parts)
	}
	return nil
}

func report(env *core.Env, p *storage.PartInfo, kmsg []storage.Finding) {
	fs := "?"
	if p.Mount != nil {
		fs = p.Mount.FS + " " + p.Mount.Dir
	}
	opt := ""
	if p.IsOpt {
		opt = " [здесь Entware]"
	}
	fmt.Fprintf(env.Out, "\n📀 %s %s (%s)%s USB %s Мбит/с\n", p.Dev, storage.Human(p.SizeBytes), fs, opt, p.USBSpeed)
	for _, f := range append(append([]storage.Finding{}, p.Findings...), kmsg...) {
		fmt.Fprintf(env.Out, "%s %s\n", f.Severity.Icon(), f.Text)
	}
	for _, a := range storage.Advice(kmsg) {
		fmt.Fprintln(env.Out, "💡", a)
	}
}

func cmdStorageDiag(ctx context.Context, env *core.Env, _ []string) error {
	parts := storage.InspectPartitions()
	if len(parts) == 0 {
		fmt.Fprintln(env.Out, "USB-накопители не найдены")
		return nil
	}
	for _, p := range parts {
		report(env, p, storage.ScanKernelLog(p.Disk))
	}
	return nil
}

func cmdStorageDoctor(ctx context.Context, env *core.Env, _ []string) error {
	parts := storage.InspectPartitions()
	if len(parts) == 0 {
		fmt.Fprintln(env.Out, "USB-накопители не найдены")
		return nil
	}
	p := parts[0]
	if len(parts) > 1 {
		var ch []core.Choice
		for _, x := range parts {
			ch = append(ch, core.Choice{ID: x.Dev, Label: x.Dev + " " + storage.Human(x.SizeBytes)})
		}
		id, err := env.UI.Choose(ctx, "Какой раздел проверяем?", ch)
		if err != nil {
			return err
		}
		for _, x := range parts {
			if x.Dev == id {
				p = x
			}
		}
	}
	kmsg := storage.ScanKernelLog(p.Disk)
	report(env, p, kmsg)
	opts := storage.Advise(p, kmsg)
	if len(opts) == 0 {
		fmt.Fprintln(env.Out, "Проблем не вижу, действий не требуется.")
		return nil
	}
	var ch []core.Choice
	for _, o := range opts {
		ch = append(ch, core.Choice{ID: o.ID, Label: o.Label, Detail: o.Why, Danger: o.Destructive})
	}
	id, err := env.UI.Choose(ctx, "Вот что я вижу (выше). Чтобы стало лучше, можно сделать так — как поступим?", ch)
	if err != nil {
		return err
	}
	var opt storage.Option
	for _, o := range opts {
		if o.ID == id {
			opt = o
		}
	}
	var plan strings.Builder
	for i, s := range opt.Steps {
		fmt.Fprintf(&plan, "%d. %s: %s\n", i+1, s.Desc, strings.Join(s.Cmd, " "))
	}
	if opt.Destructive {
		ok, err := env.UI.Confirm(ctx, "⚠️ "+opt.Why+"\nПлан:\n"+plan.String(), "/dev/"+p.Disk)
		if err != nil || !ok {
			return core.ErrCancelled
		}
	} else if len(opt.Steps) > 0 {
		ans, err := env.UI.Choose(ctx, "Выполню:\n"+plan.String(), []core.Choice{{ID: "go", Label: "Выполнить"}})
		if err != nil || ans != "go" {
			return core.ErrCancelled
		}
	}
	return storage.Run(ctx, p, opt, env.Out)
}

func partCmd(f func(ctx context.Context, env *core.Env, part string) error) func(context.Context, *core.Env, []string) error {
	return func(ctx context.Context, env *core.Env, a []string) error {
		if len(a) == 0 {
			return errors.New("укажите раздел, например sda1")
		}
		return f(ctx, env, a[0])
	}
}

func cmdStorageDisks(ctx context.Context, env *core.Env, _ []string) error {
	inv := storage.Inventory()
	if len(inv) == 0 {
		fmt.Fprintln(env.Out, "USB-накопители не найдены")
	}
	for _, d := range inv {
		fmt.Fprintf(env.Out, "💽 %s (%s)\n", d.Title(), d.Dev)
		for _, p := range d.Parts {
			state := "не подключён"
			switch {
			case p.Swap:
				state = "swap включён"
			case p.Mounted():
				state = fmt.Sprintf("%s, свободно %s из %s", p.Mount.Dir, storage.Human(p.Mount.Avail), storage.Human(p.Mount.Total))
			}
			extra := ""
			if p.IsOpt {
				extra = " [Entware /opt — защищён]"
			} else if p.System {
				extra = " [системный]"
			}
			fmt.Fprintf(env.Out, "   %s «%s» %s %s — %s %s%s\n", p.Name, p.Label, storage.FSName(p.FS), storage.Human(p.Size), state, storage.UseBadge(p.Use), extra)
		}
	}
	return nil
}

func cmdStorageEject(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 {
		return errors.New("укажите диск, например sda")
	}
	ok, err := env.UI.Confirm(ctx, "Безопасно извлечь "+a[0]+"? Разделы будут отключены.", a[0])
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return storage.Eject(ctx, a[0], env.Out)
}

func cmdStorageFormat(ctx context.Context, env *core.Env, a []string) error {
	env.SetLog()
	if len(a) < 3 {
		return errors.New("формат: format sda1 ext4|exfat|swap МЕТКА")
	}
	f := map[string]string{"ext4": storage.FmtExt4, "exfat": storage.FmtExfat, "swap": storage.FmtSwap}[strings.ToLower(a[1])]
	if f == "" {
		return fmt.Errorf("файловая система: ext4, exfat или swap")
	}
	ok, err := env.UI.Confirm(ctx, "⚠️ Все данные на "+a[0]+" будут стёрты. Форматировать в "+a[1]+" с меткой "+a[2]+"?", a[0])
	if err != nil || !ok {
		return core.ErrCancelled
	}
	rlog.PersistEvent("storage format: %s (%s, %s)", a[0], a[1], a[2])
	return storage.FormatPart(ctx, a[0], f, a[2], env.Out)
}

func cmdStorageLabel(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 2 {
		return errors.New("формат: label sda1 МЕТКА")
	}
	return storage.Relabel(ctx, a[0], a[1], env.Out)
}
