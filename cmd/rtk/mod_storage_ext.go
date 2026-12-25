//go:build !no_storage

package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/memlimit"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

// cmdStorageSpace — отчёт о месте на /opt, размерах rtk, зависимостей и доп. приложений + USB-порты/диски.
func cmdStorageSpace(ctx context.Context, env *core.Env, _ []string) error {
	ms, _ := storage.Mounts()
	opt, ok := storage.OptUsage(ms)
	if ok {
		fmt.Fprintf(env.Out, "📦 %s: %s (%s)\n", optName(opt), opt.Dev, opt.FS)
		fmt.Fprintf(env.Out, "   Занято: %s · Свободно: %s из %s\n",
			storage.Human(opt.Used), storage.Human(opt.Avail), storage.Human(opt.Total))
		if storage.LowSpace(opt) {
			fmt.Fprintln(env.Out, "   ⚠️ Мало свободного места (< 10 % или < 8 МиБ) — рекомендуется USB-накопитель.")
		}
	} else {
		fmt.Fprintln(env.Out, "📦 Хранилище Entware не найдено (нет /opt в /proc/mounts).")
	}

	if exe, err := os.Executable(); err == nil {
		fmt.Fprintf(env.Out, "\n🛠 rtk (%s): %s\n", exe, storage.Human(storage.DirSize(exe)))
	}
	var pkgs []storage.OpkgPkg
	if b, err := os.ReadFile("/opt/lib/opkg/status"); err == nil {
		pkgs = storage.ParseStatus(b)
	}
	deps := storage.RuntimeSizes("/", pkgs)
	if len(deps) > 0 {
		var sum uint64
		var parts []string
		for _, d := range deps {
			sum += d.Size
			parts = append(parts, fmt.Sprintf("%s %s", d.Name, storage.Human(d.Size)))
		}
		fmt.Fprintf(env.Out, "📚 Зависимости rtk (%s): %s\n", storage.Human(sum), strings.Join(parts, ", "))
	}

	apps := storage.AppSizes("/", pkgs)
	fmt.Fprintln(env.Out, "\n🧩 Дополнительные утилиты:")
	anyApp := false
	for _, a := range apps {
		if !a.Installed {
			continue
		}
		anyApp = true
		where := "хранилище Entware"
		if a.OnUSB {
			where = "USB"
		}
		fmt.Fprintf(env.Out, "• %s: %s (%s)\n", a.Spec.Name, storage.Human(a.Size), where)
	}
	if !anyApp {
		fmt.Fprintln(env.Out, "• Не установлены (z2k, nfqws2, AWG Manager, firc, MagiTrickle, sing-box)")
	}

	if pid := daemonPID(); pid > 0 {
		if own := procRSSKB(pid); own > 0 {
			ckb, cn := childrenRSS("/proc", pid)
			fmt.Fprintf(env.Out, "\n🧠 Память демона rtk: %s", storage.Human(uint64(own)<<10))
			if cn > 0 {
				fmt.Fprintf(env.Out, " + клиенты туннелей (%d шт.) %s = %s", cn, storage.Human(uint64(ckb)<<10), storage.Human(uint64(own+ckb)<<10))
			}
			fmt.Fprintln(env.Out)
		}
	}

	usb := storage.USB()
	fmt.Fprintf(env.Out, "\n🔌 USB: контроллеров %d, портов %d, устройств %d, дисков %d\n",
		usb.Controllers, usb.Ports, len(usb.Devices), len(usb.Disks))
	if usb.Controllers == 0 {
		fmt.Fprintln(env.Out, "   USB-портов не обнаружено.")
	} else if len(usb.Disks) == 0 {
		fmt.Fprintln(env.Out, "   Накопители не подключены. Вставьте флешку или SSD в USB-порт.")
	}
	for _, d := range usb.Disks {
		fmt.Fprintf(env.Out, "• /dev/%s — %s (%s), разделы: %v\n", d.Name, storage.Human(d.SizeBytes), d.Model, d.Parts)
	}
	return nil
}

// cmdStoragePrepare — мастер разметки USB-накопителя по назначению.
func cmdStoragePrepare(ctx context.Context, env *core.Env, a []string) error {
	env.SetLog()
	dry := false
	var diskArg string
	for _, x := range a {
		if x == "--dry" {
			dry = true
		} else if diskArg == "" {
			diskArg = x
		}
	}

	var cand []storage.Disk
	for _, d := range storage.Disks() {
		if _, err := storage.DiskGuard(d.Name); err == nil {
			cand = append(cand, d)
		}
	}
	if diskArg == "" {
		if len(cand) == 0 {
			fmt.Fprintln(env.Out, "Нет подходящих свободных USB-дисков для разметки (диск с /opt и системные диски защищены).")
			return nil
		}
		if len(cand) == 1 {
			diskArg = cand[0].Name
		} else {
			var ch []core.Choice
			for _, d := range cand {
				ch = append(ch, core.Choice{ID: d.Name, Label: fmt.Sprintf("/dev/%s · %s (%s)", d.Name, storage.Human(d.SizeBytes), d.Model)})
			}
			id, err := env.UI.Choose(ctx, "Выберите USB-накопитель для разметки (данные на нём будут СТЁРТЫ):", ch)
			if err != nil {
				return err
			}
			diskArg = id
		}
	}

	d, err := storage.DiskGuard(diskArg)
	if err != nil {
		return err
	}
	ms, _ := storage.Mounts()
	opt, _ := storage.OptUsage(ms)
	ramMB := memlimit.TotalRAMMiB("/proc/meminfo")
	opts := storage.PlanOptions{DiskBytes: d.SizeBytes, OptUsedBytes: opt.Used, RAMMiB: ramMB}

	if !dry {
		plan := storage.Plan(opts)
		ch := []core.Choice{
			{ID: "default", Label: "✅ Рекомендуемая схема", Detail: "по назначению"},
			{ID: "single", Label: "1️⃣ Один раздел RTK (ext4)", Detail: "каталоги apps/ backup/ logs/"},
		}
		if d.SizeBytes > 4*1000*1000*1000 {
			ch = append(ch,
				core.Choice{ID: "share_ext4", Label: "📂 + Общий раздел SHARE (ext4)", Detail: "для SMB/FTP/торрентов/DLNA"},
				core.Choice{ID: "share_exfat", Label: "🪟 + Общий раздел SHARE (exFAT)", Detail: "читается на Windows"},
			)
			if ramMB > 0 && ramMB <= 256 {
				ch = append(ch, core.Choice{ID: "swap", Label: "🧠 + Раздел SWAP (256 МиБ)", Detail: "⚠️ ускоряет износ флешки; RAM ≤ 256 МБ"})
			}
		}
		ch = append(ch, core.Choice{ID: "dry", Label: "👁 Только показать команды (без записи)"})
		pick, err := env.UI.Choose(ctx, fmt.Sprintf("Диск /dev/%s (%s, %s)\n\nРекомендуемый план:\n%s",
			d.Name, storage.Human(d.SizeBytes), d.Model, storage.LayoutText(plan)), ch)
		if err != nil {
			return err
		}
		switch pick {
		case "single":
			opts.SinglePart = true
		case "share_ext4":
			opts.WantShare, opts.ShareFS = true, "ext4"
		case "share_exfat":
			opts.WantShare, opts.ShareFS = true, "exfat"
		case "swap":
			opts.WantSwap, opts.SwapMiB = true, 256
		case "dry":
			dry = true
		}
	}

	if dry {
		return storage.PrepareWithOptions(ctx, d.Name, opts, true, env.Out)
	}

	finalPlan := storage.Plan(opts)
	// Двойное подтверждение перед уничтожением данных на диске.
	ans, err := env.UI.Choose(ctx, "⚠️ ВНИМАНИЕ! ВСЕ ДАННЫЕ на /dev/"+d.Name+" будут уничтожены!\n\nИтоговая схема:\n"+storage.LayoutText(finalPlan),
		[]core.Choice{{ID: "go", Label: "Продолжить к подтверждению", Danger: true}, {ID: "cancel", Label: "Отмена"}})
	if err != nil || ans != "go" {
		return core.ErrCancelled
	}
	ok, err := env.UI.Confirm(ctx, "Последнее подтверждение: отформатировать /dev/"+d.Name+" целиком?", "/dev/"+d.Name)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	rlog.PersistEvent("storage prepare: разметка /dev/%s (%d разделов)", d.Name, len(finalPlan))
	return storage.PrepareWithOptions(ctx, d.Name, opts, false, env.Out)
}

// cmdStorageServices — показывает сервисы хранения (SMB/FTP/торрент/DLNA/WebDAV/Time Machine):
// приоритет встроенным компонентам KeeneticOS, иначе пакеты Entware.
func cmdStorageServices(ctx context.Context, env *core.Env, _ []string) error {
	cmps := installedKeeneticComponents()
	opts := storage.ResolveServices(cmps)
	fmt.Fprintln(env.Out, "📂 Сервисы на пользовательском разделе (SHARE или DATA):")
	fmt.Fprintln(env.Out, "ℹ️ Разделы BACKUP и APPS никогда не открываются в общий доступ (там токены и конфиги rtk).")
	for _, o := range opts {
		if o.UseBuiltin {
			fmt.Fprintf(env.Out, "✅ %s — встроенный компонент KeeneticOS (%s)\n   CLI [?]: %s\n",
				o.Spec.Name, o.MatchedCmp, o.Spec.NdmcHint)
		} else {
			fmt.Fprintf(env.Out, "📦 %s — встроенного компонента нет; доступно через Entware: %s\n",
				o.Spec.Name, o.Spec.EntwarePkg)
		}
	}
	return nil
}

func installedKeeneticComponents() []string {
	var raw map[string]any
	if keenetic.New().Get("show/version", &raw) != nil {
		return nil
	}
	if s, ok := raw["components"].(string); ok {
		return strings.Split(s, ",")
	}
	if arr, ok := raw["components"].([]any); ok {
		var out []string
		for _, x := range arr {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// optName — «Встроенное хранилище (Entware)» или «Хранилище Entware (USB)», как в веб-интерфейсе Keenetic.
func optName(u storage.FSUsage) string {
	if strings.HasPrefix(u.Dev, "/dev/sd") {
		return "Хранилище Entware (USB)"
	}
	return "Встроенное хранилище (Entware)"
}
