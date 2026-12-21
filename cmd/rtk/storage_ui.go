//go:build !no_tgbot && !no_storage

package main

import (
	"context"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/deps"
	"github.com/nightyshell/router-toolkit/internal/memlimit"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/storage"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// Раздел «💾 Накопители и USB» в боте: обзор → карточка диска → карточка раздела, мастер разметки,
// диагностика, безопасное извлечение. Экраны — HTML для одного окна; данные кнопок короткие:
// sv:<экран> (просмотр) и sa:<действие> (выполнить, только владелец).

var (
	stInventory = storage.Inventory
	stOpt       = func() (storage.FSUsage, bool) { ms, _ := storage.Mounts(); return storage.OptUsage(ms) }
	stUSB       = func() storage.USBInfo { return storage.USBInfo{Controllers: storage.USB().Controllers} }
	stMissing   = storage.MissingTools
	stRAM       = func() int { return memlimit.TotalRAMMiB("/proc/meminfo") }
	stInspect   = storage.InspectPartitions
	stKmsg      = storage.ScanKernelLog
)

func fillStorageHooks(h *tgbot.Hooks) {
	h.StorageView = func(ctx context.Context, path string) (string, [][][2]string) { return storageView(path) }
	h.StorageAct = storageActProg
	h.StorageTitle = stActTitle
}

type btn = [2]string

var stBackRow = []btn{{"◀️ Назад", "m:" + menu.Control}, {"🏠 Меню", "nm:"}}

func stCrumb(extra ...string) string {
	return html.EscapeString(strings.Join(append([]string{menu.Breadcrumb(menu.Storage)}, extra...), " › "))
}

func stDiskCrumb(d storage.DiskView) string { return "💽 " + d.Name }

func stToDisk(d string) []btn {
	return []btn{{"◀️ Назад", "sv:d:" + d}, {"🏠 Меню", "nm:"}}
}

func stGone(what string) (string, [][][2]string) {
	return stCrumb() + "\n\n🔌 " + html.EscapeString(what) + " не найден — накопитель отключён или переразмечен.",
		[][][2]string{{{"🔄 К списку дисков", "sv:"}}, stBackRow}
}

func plural(n int, one, few, many string) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return one
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 10 || n%100 >= 20):
		return few
	}
	return many
}

// storageView — экран path.
func storageView(path string) (string, [][][2]string) {
	kind, arg, _ := strings.Cut(path, ":")
	switch kind {
	case "":
		return stOverview()
	case "d", "dg", "ej", "w":
		d, ok := stFindDisk(arg)
		if !ok {
			return stGone("Диск " + arg)
		}
		switch kind {
		case "dg":
			return stDiag(d)
		case "ej":
			return stEjectConfirm(d)
		case "w":
			return stCtor(d, "r", nil)
		}
		return stDisk(d)
	case "wz", "wk", "wf", "wl":
		f := strings.Split(arg, ":")
		d, ok := stFindDisk(f[0])
		if !ok {
			return stGone("Диск " + f[0])
		}
		switch kind {
		case "wl":
			return stWizard(d)
		case "wk", "wf":
			return stCtorConfirm(d, kind == "wf")
		}
		op := ""
		if len(f) > 1 {
			op = f[1]
		}
		return stCtor(d, op, f[2:])
	case "wp", "wc":
		dn, preset, _ := strings.Cut(arg, ":")
		d, ok := stFindDisk(dn)
		if !ok {
			return stGone("Диск " + dn)
		}
		return stWizardPreview(d, preset, kind == "wc")
	case "p", "pf", "pl", "pc", "rl":
		f := strings.Split(arg, ":")
		p, d, ok := stFindPart(f[0])
		if !ok {
			return stGone("Раздел " + f[0])
		}
		switch {
		case kind == "pf":
			return stFormatPick(d, p)
		case kind == "pl" && len(f) == 2:
			return stLabelPick(d, p, f[1])
		case kind == "pc" && len(f) == 3:
			return stFormatConfirm(d, p, f[1], f[2])
		case kind == "rl":
			return stRelabelPick(d, p)
		}
		return stPart(d, p)
	}
	return stOverview()
}

func stFindDisk(name string) (storage.DiskView, bool) {
	for _, d := range stInventory() {
		if d.Name == name {
			return d, true
		}
	}
	return storage.DiskView{}, false
}

func stFindPart(name string) (storage.PartView, storage.DiskView, bool) {
	for _, d := range stInventory() {
		if p, ok := d.Part(name); ok {
			return p, d, true
		}
	}
	return storage.PartView{}, storage.DiskView{}, false
}

func stOverview() (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb() + "\n")
	if u, ok := stOpt(); ok && !strings.HasPrefix(u.Dev, "/dev/sd") { // Entware на встроенной памяти
		fs := strings.ToUpper(u.FS)
		if fs == "" {
			fs = "UBIFS"
		}
		fmt.Fprintf(&sb, "\n💾 <b>Встроенное хранилище</b> · %s\n   %s\n└─ %s %s · %s / %s (свободно %s) · 🧩 Entware",
			html.EscapeString(fs), diskMap([]uint64{u.Total}, u.Total), partColor(0), fillBar(u.Used, u.Total), storage.Human(u.Used), storage.Human(u.Total), storage.Human(u.Avail))
		if storage.LowSpace(u) {
			sb.WriteString("\n⚠️ Мало места — перенесите приложения и бэкапы на USB-накопитель.")
		}
		sb.WriteString("\n")
	}
	inv := stInventory()
	var rows [][][2]string
	if len(inv) == 0 {
		if stUSB().Controllers == 0 {
			sb.WriteString("\n🔌 USB-портов не обнаружено — накопитель подключить некуда.")
		} else {
			sb.WriteString("\n🔌 <b>USB-накопители не подключены.</b>\nВставьте флешку или SSD в USB-порт роутера и нажмите «🔄 Обновить».")
		}
	}
	for _, d := range inv {
		sb.WriteString("\n" + stDiskHead(d) + "\n   " + diskMap(diskSizes(d), d.Size))
		un := diskUnalloc(d)
		for i, p := range d.Parts {
			last := i == len(d.Parts)-1 && un == 0
			br, cont := "├─ ", "│  "
			if last {
				br, cont = "└─ ", "   "
			}
			sb.WriteString("\n" + br + partColor(i) + " " + stTreeLine(p))
			if u, t, ok := partUsage(p); ok {
				sb.WriteString("\n" + cont + fillBar(u, t) + " · " + storage.Human(u) + " / " + storage.Human(t))
			}
		}
		if un > 0 {
			sb.WriteString("\n└─ " + mapFree + " Неразмечено · " + storage.Human(un))
		}
		sb.WriteString("\n")
		rows = append(rows, []btn{{"💽 " + d.Name + " · " + storage.Human(d.Size), "sv:d:" + d.Name}})
	}
	rows = append(rows,
		[]btn{{"📊 Место в хранилище", "c:storage_space"}, {"🛡 Бэкапы", "c:backup_list"}},
		[]btn{{"📂 Сервисы на USB", "c:storage_services"}, {"🔄 Обновить", "sv:"}},
		stBackRow)
	return strings.TrimRight(sb.String(), "\n"), rows
}

// stDiskHead — «💽 <b>sda</b> · JetFlash Transcend 4GB · 3.7 GiB · USB 2.0».
func stDiskHead(d storage.DiskView) string {
	t := "💽 <b>" + d.Name + "</b>"
	if m := strings.TrimSpace(strings.TrimSpace(d.Vendor) + " " + d.Model); m != "" {
		t += " · " + html.EscapeString(m)
	}
	t += " · " + storage.Human(d.Size)
	if d.USB != "" {
		t += " · " + d.USB
	}
	return t
}

// stTreeLine — ветка раздела: «<code>sda1</code> «ENTWARE» · ext4 · 24.0 KiB / 3.6 GiB · 📦 Приложения».
func stTreeLine(p storage.PartView) string {
	t := "<code>" + p.Name + "</code>"
	if p.Label != "" {
		t += " «" + html.EscapeString(p.Label) + "»"
	}
	t += " · " + html.EscapeString(storage.FSName(p.FS))
	if _, _, ok := partUsage(p); !ok {
		t += " · " + storage.Human(p.Size)
	}
	if r := stRoles(p); r != "" {
		t += " · " + r
	}
	if !p.Mounted() && p.FS != "swap" {
		t += " · не подключён"
	}
	return t
}

// stHasDir — есть ли каталог (подменяется в тестах).
var stHasDir = func(path string) bool { st, err := os.Stat(path); return err == nil && st.IsDir() }

// stRoles — фактические роли раздела: Entware — только там, где реально смонтирован /opt; swap — с состоянием;
// бэкапы/приложения — по каталогам rtk-backup / rtk-apps (или метке); exFAT/FAT/NTFS и DATA — данные.
func stRoles(p storage.PartView) string {
	if p.FS == "swap" {
		if p.Swap {
			return "⚡ Swap (активен)"
		}
		return "⚡ Swap (выкл)"
	}
	var r []string
	if p.IsOpt {
		r = append(r, "🧩 Entware")
	}
	has := func(names ...string) bool {
		if !p.Mounted() {
			return false
		}
		for _, n := range names {
			if stHasDir(filepath.Join(p.Mount.Dir, n)) {
				return true
			}
		}
		return false
	}
	backup := has("rtk-backup", "backup") || p.Use == storage.UseBackup
	data := p.Use == storage.UseData || p.FS == "exfat" || p.FS == "vfat" || p.FS == "ntfs"
	apps := !p.IsOpt && (has("rtk-apps", "apps") || p.Use == storage.UseApps || strings.HasPrefix(p.FS, "ext") && !backup && !data)
	if apps {
		r = append(r, "📦 Приложения")
	}
	if backup {
		r = append(r, "🛡 Бэкапы")
	}
	if data && !apps && !backup {
		r = append(r, "📂 Данные")
	}
	return strings.Join(r, " · ")
}

func stPartLine(p storage.PartView) string {
	var b strings.Builder
	name := p.Name
	if p.Label != "" {
		name += " «" + p.Label + "»"
	}
	fmt.Fprintf(&b, "<b>%s</b> · %s · %s", html.EscapeString(name), html.EscapeString(storage.FSName(p.FS)), storage.Human(p.Size))
	switch {
	case p.Swap:
		b.WriteString("\n   ⚡ swap включён")
	case p.Mounted():
		fmt.Fprintf(&b, "\n   📁 <code>%s</code>", html.EscapeString(p.Mount.Dir))
	case p.FS == "swap":
		b.WriteString("\n   ⚡ swap выключен")
	default:
		b.WriteString("\n   ⏏️ не подключён")
	}
	if p.IsOpt {
		b.WriteString(" · 🧩 здесь Entware — защищён")
	} else if p.System {
		b.WriteString(" · 🔒 системный")
	}
	if r := stRoles(p); r != "" && p.FS != "swap" && !p.IsOpt {
		b.WriteString(" · " + r)
	}
	if u, t, ok := partUsage(p); ok {
		free := t - u
		if p.Mounted() {
			free = p.Mount.Avail
		}
		fmt.Fprintf(&b, "\n   %s · занято %s из %s · свободно %s", fillBar(u, t), storage.Human(u), storage.Human(t), storage.Human(free))
	}
	return b.String()
}

func stDisk(d storage.DiskView) (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d)) + "\n\n")
	fmt.Fprintf(&sb, "💽 <b>%s</b>", html.EscapeString(d.Title()))
	info := []string{"<code>" + d.Dev + "</code>"}
	if d.USB != "" {
		info = append(info, d.USB)
	} else if d.Transport != "" {
		info = append(info, strings.ToUpper(d.Transport))
	}
	if d.Removable {
		info = append(info, "съёмный")
	}
	sb.WriteString("\n" + strings.Join(info, " · "))
	if d.HostsOpt {
		sb.WriteString("\n🧩 На диске работает Entware: разметка и извлечение заблокированы.")
	}
	if len(d.Parts) == 0 {
		sb.WriteString("\n\nРазделов нет — разметьте диск мастером.")
	}
	var rows [][][2]string
	sb.WriteString("\n\n" + diskMap(diskSizes(d), d.Size))
	for i, p := range d.Parts {
		sb.WriteString("\n\n" + partColor(i) + " " + stPartLine(p))
		lbl := p.Name
		if p.Label != "" {
			lbl += " «" + p.Label + "»"
		}
		rows = append(rows, []btn{{"🗂 " + lbl + " · " + storage.Human(p.Size), "sv:p:" + p.Name}})
	}
	if un := diskUnalloc(d); un > 0 && len(d.Parts) > 0 {
		sb.WriteString("\n\n" + mapFree + " Неразмечено · " + storage.Human(un))
	}

	var act []btn
	if !d.Protected() {
		act = append(act, btn{"🛠 Разметить диск", "sv:w:" + d.Name})
	}
	act = append(act, btn{"🩺 Диагностика", "sv:dg:" + d.Name})
	rows = append(rows, act)
	if !d.Protected() {
		rows = append(rows, []btn{{"⏏️ Безопасно извлечь", "sv:ej:" + d.Name}})
	}
	rows = append(rows, []btn{{"◀️ Назад", "sv:"}, {"🏠 Меню", "nm:"}})
	return sb.String(), rows
}

func stPart(d storage.DiskView, p storage.PartView) (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d), "🗂 "+p.Name) + "\n\n" + stPartLine(p))
	fmt.Fprintf(&sb, "\n\n<code>%s</code>", p.Dev)
	var rows [][][2]string
	if p.Protected() {
		sb.WriteString("\n🔒 Этот раздел защищён: отключать, форматировать и менять метку нельзя.")
	} else {
		switch {
		case p.FS == "swap" && p.Swap:
			rows = append(rows, []btn{{"⚡ Выключить swap", "sa:s0:" + p.Name}})
		case p.FS == "swap":
			rows = append(rows, []btn{{"⚡ Включить swap", "sa:s1:" + p.Name}})
		case p.Mounted():
			rows = append(rows, []btn{{"⏏️ Отключить", "sa:um:" + p.Name}})
		case p.FS != "":
			rows = append(rows, []btn{{"📁 Подключить", "sa:mt:" + p.Name}})
		}
		var r []btn
		if strings.HasPrefix(p.FS, "ext") || p.FS == "swap" {
			r = append(r, btn{"🏷 Метка", "sv:rl:" + p.Name})
		}
		if !d.HostsOpt {
			r = append(r, btn{"🧹 Форматировать", "sv:pf:" + p.Name})
		}
		if len(r) > 0 {
			rows = append(rows, r)
		}
	}
	if strings.HasPrefix(p.FS, "ext") {
		rows = append(rows, []btn{{"🔍 Проверить ФС (только чтение)", "sa:fk:" + p.Name}})
	}
	if p.Mounted() && !p.Protected() {
		rows = append(rows, []btn{{"⚡ Тест скорости (16 МБ)", "sa:rw:" + p.Name}})
	}
	rows = append(rows, stToDisk(d.Name))
	return sb.String(), rows
}

func stFormatPick(d storage.DiskView, p storage.PartView) (string, [][][2]string) {
	t := stCrumb(stDiskCrumb(d), "🗂 "+p.Name, "🧹 Формат") + "\n\nВ какую файловую систему отформатировать <b>" + p.Name + "</b> (" + storage.Human(p.Size) + ")?" +
		"\n\n• <b>ext4</b> — для приложений, бэкапов и данных роутера\n• <b>exFAT</b> — файлы для ПК (Windows/macOS), без прав и симлинков\n• <b>NTFS</b> — внешний диск для Windows (журнал), сильнее грузит CPU\n• <b>swap</b> — подкачка (изнашивает флешку)"
	return t, [][][2]string{{{"ext4", "sv:pl:" + p.Name + ":" + storage.FmtExt4}, {"exFAT", "sv:pl:" + p.Name + ":" + storage.FmtExfat}, {"NTFS", "sv:pl:" + p.Name + ":" + storage.FmtNTFS}, {"swap", "sv:pl:" + p.Name + ":" + storage.FmtSwap}},
		{{"◀️ Назад", "sv:p:" + p.Name}, {"🏠 Меню", "nm:"}}}
}

var stLabels = map[string][]string{
	storage.FmtExt4:  {"APPS", "BACKUP", "DATA", "RTK"},
	storage.FmtExfat: {"SHARE", "DATA"},
	storage.FmtNTFS:  {"SHARE", "DATA"},
	storage.FmtSwap:  {"SWAP"},
}

func stLabelPick(d storage.DiskView, p storage.PartView, f string) (string, [][][2]string) {
	ls, ok := stLabels[f]
	if !ok {
		return stPart(d, p)
	}
	t := stCrumb(stDiskCrumb(d), "🗂 "+p.Name, "🧹 Формат") + "\n\nМетка раздела (под ней KeeneticOS подключит его в <code>/tmp/mnt/&lt;метка&gt;</code>):" +
		"\n• APPS — приложения · BACKUP — бэкапы Entware · DATA — данные (без журнала) · RTK — всё в одном · SHARE — общий"
	var r []btn
	for _, l := range ls {
		r = append(r, btn{l, "sv:pc:" + p.Name + ":" + f + ":" + l})
	}
	return t, [][][2]string{r, {{"◀️ Назад", "sv:pf:" + p.Name}, {"🏠 Меню", "nm:"}}}
}

func stFormatConfirm(d storage.DiskView, p storage.PartView, f, label string) (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d), "🗂 "+p.Name, "🧹 Формат") + "\n\n")
	if p.Protected() || d.HostsOpt {
		sb.WriteString("🔒 Этот раздел защищён — форматировать нельзя.")
		return sb.String(), [][][2]string{stToDisk(d.Name)}
	}
	fmt.Fprintf(&sb, "⚠️ <b>Все данные на %s будут стёрты!</b>\n\n%s (%s, сейчас %s) → <b>%s</b>, метка <b>%s</b>",
		p.Name, p.Name, storage.Human(p.Size), html.EscapeString(storage.FSName(p.FS)), map[string]string{storage.FmtExt4: "ext4", storage.FmtExfat: "exFAT", storage.FmtNTFS: "NTFS", storage.FmtSwap: "swap"}[f], html.EscapeString(label))
	if p.Mounted() || p.Swap {
		sb.WriteString("\nПеред форматированием раздел будет отключён.")
	}
	sb.WriteString("\nОстальные разделы диска не меняются. Недостающая программа (" + strings.Join(storage.FormatTools(f), ", ") + ") будет установлена из Entware.")
	return sb.String(), [][][2]string{{{"🧨 Стереть и отформатировать", "sa:f:" + p.Name + ":" + f + ":" + label}},
		{{"✖️ Отмена", "sv:p:" + p.Name}}}
}

func stRelabelPick(d storage.DiskView, p storage.PartView) (string, [][][2]string) {
	ls := stLabels[storage.FmtExt4]
	if p.FS == "swap" {
		ls = stLabels[storage.FmtSwap]
	}
	t := stCrumb(stDiskCrumb(d), "🗂 "+p.Name, "🏷 Метка") + "\n\nНовая метка для <b>" + p.Name + "</b> (данные сохранятся; раздел будет отключён — KeeneticOS подключит его под новым именем):"
	var r []btn
	for _, l := range ls {
		if l != p.Label {
			r = append(r, btn{l, "sa:rl:" + p.Name + ":" + l})
		}
	}
	return t, [][][2]string{r, {{"◀️ Назад", "sv:p:" + p.Name}, {"🏠 Меню", "nm:"}}}
}

func stWizard(d storage.DiskView) (string, [][][2]string) {
	t := stCrumb(stDiskCrumb(d), "🛠 Разметка") + "\n\nКак использовать <b>" + html.EscapeString(d.Title()) + "</b>? Сначала покажу точную таблицу разделов — диск не изменится до подтверждения."
	if d.Protected() {
		return t + "\n\n🔒 На этом диске Entware или системные разделы — размечать нельзя.", [][][2]string{stToDisk(d.Name)}
	}
	var rows [][][2]string
	for _, p := range storage.Presets {
		if len(storage.Plan(storage.PlanOptions{DiskBytes: d.Size, Preset: p.ID, RAMMiB: stRAM()})) == 0 {
			continue
		}
		t += "\n• " + p.Title + " — " + p.Hint
		rows = append(rows, []btn{{p.Title, "sv:wp:" + d.Name + ":" + p.ID}})
	}
	return t, append(rows, stToDisk(d.Name))
}

func stPlanOpts(d storage.DiskView, preset string) storage.PlanOptions {
	o := storage.PlanOptions{DiskBytes: d.Size, Preset: preset, RAMMiB: stRAM()}
	if u, ok := stOpt(); ok {
		o.OptUsedBytes = u.Used
	}
	return o
}

func stUseIcon(role string) string {
	return map[string]string{storage.RoleApps: "📦", storage.RoleBackup: "🛡", storage.RoleData: "📂", storage.RoleSwap: "⚡", storage.RoleShare: "🪟", storage.RoleSingle: "1️⃣"}[role]
}

// PlanHTML — таблица разделов плана.
func stPlanHTML(plan []storage.PartPlan, disk uint64) string {
	var b strings.Builder
	sizes := make([]uint64, len(plan))
	for i, p := range plan {
		sizes[i] = p.SizeBytes
	}
	b.WriteString("\n" + diskMap(sizes, disk))
	for i, p := range plan {
		fs := storage.FSName(p.FS)
		switch {
		case p.FS == "linux-swap":
			fs = "swap"
		case p.FS == "ext4" && p.Journal:
			fs = "ext4 (журнал)"
		case p.FS == "ext4":
			fs = "ext4 (без журнала)"
		}
		fmt.Fprintf(&b, "\n%s %d · %s <b>%s</b> · %s · %s", partColor(i), p.Num, stUseIcon(p.Role), p.Label, fs, storage.Human(p.SizeBytes))
		if p.Note != "" && strings.HasPrefix(p.Note, "⚠️") {
			b.WriteString(" " + html.EscapeString(p.Note))
		}
	}
	return b.String()
}

func stWizardPreview(d storage.DiskView, preset string, final bool) (string, [][][2]string) {
	pr, ok := storage.PresetByID(preset)
	plan := storage.Plan(stPlanOpts(d, preset))
	if !ok || len(plan) == 0 {
		return stWizard(d)
	}
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d), "🛠 Разметка") + "\n\n")
	if d.Protected() {
		sb.WriteString("🔒 На этом диске Entware или системные разделы — размечать нельзя.")
		return sb.String(), [][][2]string{stToDisk(d.Name)}
	}
	fmt.Fprintf(&sb, "<b>%s</b> на <code>%s</code> (%s):\n%s\n\nТаблица GPT, выравнивание 4 МиБ, монтирование с noatime.", pr.Title, d.Dev, storage.Human(d.Size), stPlanHTML(plan, d.Size))
	if miss := stMissing(plan...); len(miss) > 0 {
		var pk []string
		for _, m := range miss {
			if p := deps.BinPkg[m]; p != "" {
				pk = append(pk, p)
			}
		}
		fmt.Fprintf(&sb, "\n📦 Будут установлены пакеты Entware: %s", html.EscapeString(strings.Join(dedup(pk), ", ")))
	}
	var mounted []string
	for _, p := range d.Parts {
		if p.Mounted() || p.Swap {
			mounted = append(mounted, p.Name)
		}
	}
	if len(mounted) > 0 {
		sb.WriteString("\nПодключённые разделы (" + strings.Join(mounted, ", ") + ") будут отключены.")
	}
	if !final {
		sb.WriteString("\n\n⚠️ Все данные на " + d.Name + " будут стёрты.")
		return sb.String(), [][][2]string{{{"➡️ Продолжить", "sv:wc:" + d.Name + ":" + preset}},
			{{"◀️ Другая схема", "sv:wl:" + d.Name}, {"✖️ Отмена", "sv:d:" + d.Name}}}
	}
	sb.WriteString("\n\n🧨 <b>Последнее подтверждение: стереть ВЕСЬ диск " + d.Name + " и разметить?</b>")
	return sb.String(), [][][2]string{{{"🧨 Стереть " + d.Name + " и разметить", "sa:w:" + d.Name + ":" + preset}},
		{{"✖️ Отмена", "sv:d:" + d.Name}}}
}

func dedup(s []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func stDiag(d storage.DiskView) (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d), "🩺 Диагностика") + "\n")
	var rows [][][2]string
	for _, p := range stInspect() {
		if p.Disk != d.Name {
			continue
		}
		fmt.Fprintf(&sb, "\n<code>%s</code> · %s", p.Dev, storage.Human(p.SizeBytes))
		if v := storage.USBVersion(p.USBSpeed); v != "" {
			fmt.Fprintf(&sb, " · %s (%s Мбит/с)", v, html.EscapeString(p.USBSpeed))
		} else if p.USBSpeed != "" {
			fmt.Fprintf(&sb, " · USB %s Мбит/с", html.EscapeString(p.USBSpeed))
		}
		for _, f := range p.Findings {
			sb.WriteString("\n" + f.Severity.Icon() + " " + textx.HTMLPaths(f.Text))
		}
		sb.WriteString("\n")
		if p.Mount != nil && !p.IsOpt {
			rows = append(rows, []btn{{"⚡ Тест скорости " + strings.TrimPrefix(p.Dev, "/dev/"), "sa:rw:" + strings.TrimPrefix(p.Dev, "/dev/")}})
		}
	}
	km := stKmsg(d.Name)
	sb.WriteString("\n<b>Журнал ядра</b>")
	if len(km) == 0 {
		sb.WriteString("\n✅ Ошибок USB и ФС с момента загрузки нет.")
	}
	for _, f := range km {
		sb.WriteString("\n" + f.Severity.Icon() + " " + textx.HTMLPaths(f.Text))
	}
	for _, a := range storage.Advice(km) {
		sb.WriteString("\n💡 " + textx.HTMLPaths(a))
	}
	rows = append(rows, []btn{{"🧰 Мастер: исправить флешку", "c:storage_doctor"}}, stToDisk(d.Name))
	return strings.TrimRight(sb.String(), "\n"), rows
}

func stEjectConfirm(d storage.DiskView) (string, [][][2]string) {
	t := stCrumb(stDiskCrumb(d), "⏏️ Извлечь") + "\n\n"
	if d.Protected() {
		return t + "🔒 На этом диске работает Entware или система — извлекать нельзя.", [][][2]string{stToDisk(d.Name)}
	}
	t += "Безопасно извлечь <b>" + html.EscapeString(d.Title()) + "</b>?\nЗапишу кеш на диск, выключу swap, отключу разделы и отключу устройство — после этого его можно вынимать."
	return t, [][][2]string{{{"⏏️ Извлечь", "sa:ej:" + d.Name}}, {{"✖️ Отмена", "sv:d:" + d.Name}}}
}

// storageAct выполняет действие кнопки sa:… и возвращает экран, на который вернуться.
func storageAct(ctx context.Context, act string, out io.Writer) (string, error) {
	f := strings.Split(act, ":")
	if len(f) < 2 {
		return "", fmt.Errorf("неизвестное действие")
	}
	arg := f[1]
	back := "p:" + arg
	switch f[0] {
	case "um":
		return back, storage.Unmount(ctx, arg, out)
	case "mt":
		_, err := storage.MountPart(ctx, arg, out)
		return back, err
	case "s1", "s0":
		return back, storage.Swap(ctx, arg, f[0] == "s1", out)
	case "fk":
		return back, storage.CheckFS(ctx, arg, out)
	case "rw":
		p, d, err := storage.Locate(arg)
		if err != nil {
			return "", err
		}
		if !p.Mounted() || p.Protected() {
			return "d:" + d.Name, fmt.Errorf("тест скорости — только на подключённом разделе без Entware")
		}
		fmt.Fprintln(out, storage.RWTestWithProgress(ctx, p.Mount.Dir, stRWMB, storage.ProgressOf(ctx)))
		return back, nil
	case "f":
		if len(f) != 4 {
			return back, fmt.Errorf("неверные данные кнопки")
		}
		rlog.PersistEvent("storage: форматирование %s (%s, %s)", arg, f[2], f[3])
		return back, storage.FormatPart(ctx, arg, f[2], f[3], out)
	case "rl":
		if len(f) != 3 {
			return back, fmt.Errorf("неверные данные кнопки")
		}
		return back, storage.Relabel(ctx, arg, f[2], out)
	case "ej":
		if err := storage.Eject(ctx, arg, out); err != nil {
			return "d:" + arg, err
		}
		return "", nil
	case "wd":
		d, ok := stFindDisk(arg)
		if !ok {
			return "", fmt.Errorf("диск %s не найден", arg)
		}
		dr := stDraftGet(d, false)
		plan := dr.Plan()
		if len(plan) == 0 {
			return "w:" + arg, fmt.Errorf("таблица разделов не подходит для диска")
		}
		if _, err := storage.DiskGuard(arg); err != nil {
			return "d:" + arg, err
		}
		if miss := stMissing(plan...); len(miss) > 0 {
			if err := deps.EnsureBins(ctx, out, miss...); err != nil {
				return "d:" + arg, fmt.Errorf("%v. Диск не тронут", err)
			}
		}
		rlog.PersistEvent("storage: разметка /dev/%s конструктором (%d разделов)", arg, len(plan))
		o := stPlanOpts(d, "")
		o.Custom = plan
		err := storage.PrepareWithOptions(ctx, arg, o, false, out)
		if err == nil {
			stDraftDrop(arg)
		}
		return "d:" + arg, err
	case "w":
		if len(f) != 3 {
			return "d:" + arg, fmt.Errorf("неверные данные кнопки")
		}
		d, ok := stFindDisk(arg)
		if !ok {
			return "", fmt.Errorf("диск %s не найден", arg)
		}
		o := stPlanOpts(d, f[2])
		plan := storage.Plan(o)
		if len(plan) == 0 {
			return "d:" + arg, fmt.Errorf("схема не подходит для этого диска")
		}
		if _, err := storage.DiskGuard(arg); err != nil {
			return "d:" + arg, err
		}
		if miss := stMissing(plan...); len(miss) > 0 {
			if err := deps.EnsureBins(ctx, out, miss...); err != nil {
				return "d:" + arg, fmt.Errorf("%v. Диск не тронут", err)
			}
		}
		rlog.PersistEvent("storage: разметка /dev/%s по схеме %s (%d разделов)", arg, f[2], len(plan))
		return "d:" + arg, storage.PrepareWithOptions(ctx, arg, o, false, out)
	}
	return "", fmt.Errorf("неизвестное действие %q", f[0])
}

// stActTitle — заголовок живого экрана действия.
func stActTitle(act string) string {
	f := strings.Split(act, ":")
	if len(f) < 2 {
		return "Выполняю"
	}
	a := f[1]
	switch f[0] {
	case "um":
		return "⏏️ Отключение " + a
	case "mt":
		return "📁 Подключение " + a
	case "s1":
		return "⚡ Включение swap " + a
	case "s0":
		return "⚡ Выключение swap " + a
	case "fk":
		return "🔍 Проверка ФС " + a
	case "rw":
		return fmt.Sprintf("⚡ Тест скорости %s (%d МБ)", a, stRWMB)
	case "f":
		return "🧹 Форматирование " + a
	case "rl":
		return "🏷 Смена метки " + a
	case "ej":
		return "⏏️ Извлечение " + a
	case "wd":
		return "🛠 Разметка " + a + " (конструктор)"
	case "w":
		return "🛠 Разметка " + a
	}
	return "Выполняю"
}

const stRWMB = 16

// storageActProg — storageAct с живым ходом: этапы модуля storage → экран бота.
func storageActProg(ctx context.Context, act string, out io.Writer, prog func(tgbot.ActProgress)) (string, error) {
	title := stActTitle(act)
	if prog == nil {
		prog = func(tgbot.ActProgress) {}
	}
	prog(tgbot.ActProgress{Title: title})
	ctx = storage.WithProgress(ctx, func(p storage.Progress) {
		prog(tgbot.ActProgress{Title: title, Step: p.Step, Steps: p.Steps, Stage: p.Stage, Done: p.Done, Total: p.Total, Rate: p.Rate})
	})
	return storageAct(ctx, act, out)
}
