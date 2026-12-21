//go:build !no_tgbot && !no_storage

package main

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"sync"

	"github.com/nightyshell/router-toolkit/internal/deps"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

// Черновики конструктора разметки — только в памяти (без записи на флеш), по одному на диск.
var (
	stDraftMu sync.Mutex
	stDrafts  = map[string]*storage.Draft{}
)

const stDraftMax = 8

// stDraftGet — черновик диска; reset или смена размера диска — новый по умолчанию.
func stDraftGet(d storage.DiskView, reset bool) *storage.Draft {
	stDraftMu.Lock()
	defer stDraftMu.Unlock()
	dr := stDrafts[d.Name]
	if reset || dr == nil || dr.DiskBytes != d.Size {
		dr = storage.NewDraft(d.Size)
		if dr == nil {
			delete(stDrafts, d.Name)
			return nil
		}
		if len(stDrafts) >= stDraftMax {
			for k := range stDrafts {
				delete(stDrafts, k)
				break
			}
		}
		stDrafts[d.Name] = dr
	}
	return dr
}

func stDraftDrop(name string) {
	stDraftMu.Lock()
	delete(stDrafts, name)
	stDraftMu.Unlock()
}

// stShort — короткий размер для кнопок: 512M, 3.2G.
func stShort(m uint64) string {
	if m < 1024 {
		return fmt.Sprintf("%dM", m)
	}
	g := float64(m) / 1024
	if g >= 100 {
		return fmt.Sprintf("%.0fG", g)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", g), ".0") + "G"
}

func stFSLabel(fs string, journal bool) string {
	switch fs {
	case "linux-swap":
		return "swap"
	case "exfat":
		return "exFAT"
	case "ntfs":
		return "NTFS"
	}
	if journal {
		return "ext4 (журнал)"
	}
	return "ext4 (без журнала)"
}

const stFSHint = "<blockquote expandable>💡 <b>Какую ФС выбрать для DATA</b>\n" +
	"• <b>ext4</b> (без журнала) — быстрее всех и минимум нагрузки на CPU; лучший выбор для SMB (Samba) и торрентов.\n" +
	"• <b>exFAT</b> — для переносной флешки под Windows/Mac без лимита 4 ГБ; чуть выше нагрузка на CPU, без журнала.\n" +
	"• <b>NTFS</b> — для внешнего HDD/SSD под прямое подключение к Windows (есть журнал), но заметно сильнее грузит CPU роутера.</blockquote>"

const stJournalHint = "<blockquote expandable>💡 <b>Зачем нужен журнал ext4</b>\n" +
	"• <b>Вкл</b> (по умолчанию) — защищает приложения и бэкапы при внезапном отключении питания; нагрузка на запись небольшая (пишут редко).\n" +
	"• <b>Выкл</b> — меньше записей и износа для старых или бюджетных USB-флешек (режим для «устающих» флешек), но после сбоя питания может понадобиться проверка ФС (e2fsck).</blockquote>"

func stOnOff(v bool) string {
	if v {
		return "вкл"
	}
	return "выкл"
}

// stCtorApply — операция над черновиком. Возвращает индекс раздела для экрана правки (-1 — главный экран).
func stCtorApply(dr *storage.Draft, op string, a []string) int {
	idx := func() int {
		if len(a) == 0 {
			return -1
		}
		i, err := strconv.Atoi(a[0])
		if err != nil || i < 0 || i >= len(dr.Parts) {
			return -1
		}
		return i
	}
	switch op {
	case "t":
		if len(a) == 1 {
			dr.Toggle(map[string]string{"a": storage.RoleApps, "b": storage.RoleBackup, "s": storage.RoleSwap}[a[0]])
		}
	case "a":
		if dr.AddData() {
			return len(dr.Parts) - 1
		}
	case "p":
		if len(a) == 1 {
			dr.WholeDisk(map[string]string{"e4": "ext4", "ex": "exfat", "nt": "ntfs"}[a[0]])
		}
	case "j":
		dr.ToggleJournal()
		return idx()
	case "e":
		return idx()
	case "g":
		i := idx()
		if i >= 0 && len(a) == 2 {
			if v, err := strconv.ParseInt(a[1], 10, 64); err == nil && v > -1<<30 && v < 1<<30 {
				dr.Resize(i, v)
			}
		}
		return i
	case "f":
		i := idx()
		if i >= 0 {
			dr.SetFS(i, storage.DataFSNext(dr.Parts[i].FS))
		}
		return i
	case "x":
		if i := idx(); i >= 0 {
			dr.Remove(i)
		}
	}
	return -1
}

// stCtorTable — карта и нумерованный список разделов черновика.
func stCtorTable(dr *storage.Draft, plan []storage.PartPlan, sel int) string {
	var b strings.Builder
	sizes := make([]uint64, len(plan))
	for i, p := range plan {
		sizes[i] = p.SizeBytes
	}
	usable := dr.UsableMiB() << 20
	b.WriteString(diskMap(sizes, usable))
	for i, p := range plan {
		mark := ""
		if i == sel {
			mark = " ◀️"
		}
		pct := p.SizeBytes * 100 / usable
		fmt.Fprintf(&b, "\n%s %d · %s <b>%s</b> · %s · %s · %d%%%s", partColor(i), p.Num, stUseIcon(p.Role), p.Label,
			stFSLabel(p.FS, p.Journal), storage.Human(p.SizeBytes), pct, mark)
	}
	if f := dr.FreeMiB(); f > 0 {
		fmt.Fprintf(&b, "\n%s Неразмечено · %s", mapFree, storage.Human(f<<20))
	}
	return b.String()
}

// stCtor — главный экран конструктора (sel < 0) или правка раздела.
func stCtor(d storage.DiskView, op string, a []string) (string, [][][2]string) {
	head := stCrumb(stDiskCrumb(d), "🛠 Разметка") + "\n\n"
	if d.Protected() {
		return head + "🔒 На этом диске Entware или системные разделы — размечать нельзя.", [][][2]string{stToDisk(d.Name)}
	}
	dr := stDraftGet(d, op == "r")
	if dr == nil {
		return head + "Диск слишком мал для разметки.", [][][2]string{stToDisk(d.Name)}
	}
	sel := stCtorApply(dr, op, a)
	plan := dr.Plan()
	cb := func(s string) string { return "sv:wz:" + d.Name + ":" + s }
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s<b>Конструктор разделов</b> · <code>%s</code> · %s\n\n%s", head, d.Dev, storage.Human(d.Size), stCtorTable(dr, plan, sel))
	if sel >= 0 {
		return stCtorEdit(&sb, d, dr, sel, cb)
	}
	sb.WriteString("\n\nНажмите раздел, чтобы изменить размер или ФС. Место на диске не растёт: что добавили одному разделу — убавится у других.")
	if dr.HasJournaled() {
		sb.WriteString("\n📓 Журнал APPS/BACKUP: <b>" + stOnOff(dr.ServiceJournal) + "</b>\n" + stJournalHint)
	}
	if dr.Has(storage.RoleSwap) {
		sb.WriteString("\n⚡ Swap ускоряет износ флешки; при достаточной ОЗУ обычно не нужен.")
	}
	sw := func(role, k, name string) btn {
		m := "⬜ "
		if dr.Has(role) {
			m = "✅ "
		}
		return btn{m + name, cb("t:" + k)}
	}
	rows := [][][2]string{{sw(storage.RoleApps, "a", "📦 APPS"), sw(storage.RoleBackup, "b", "🛡 BACKUP"), sw(storage.RoleSwap, "s", "⚡ SWAP")}}
	var r []btn
	for i, p := range plan {
		r = append(r, btn{partColor(i) + " " + p.Label + " · " + stShort(p.SizeBytes>>20), cb("e:" + strconv.Itoa(i))})
		if len(r) == 2 {
			rows, r = append(rows, r), nil
		}
	}
	if len(r) > 0 {
		rows = append(rows, r)
	}
	var r2 []btn
	if dr.DataCount() < storage.DraftMaxData {
		r2 = append(r2, btn{"➕ Добавить DATA", cb("a")})
	}
	if dr.HasJournaled() {
		r2 = append(r2, btn{"📓 Журнал APPS/BACKUP: " + stOnOff(dr.ServiceJournal), cb("j")})
	}
	if len(r2) > 0 {
		rows = append(rows, r2)
	}
	rows = append(rows, []btn{{"1️⃣ Весь диск ext4", cb("p:e4")}, {"🪟 Весь диск exFAT", cb("p:ex")}},
		[]btn{{"➡️ Продолжить", "sv:wk:" + d.Name}},
		[]btn{{"📋 Готовые схемы", "sv:wl:" + d.Name}, {"✖️ Отмена", "sv:d:" + d.Name}})
	return sb.String(), rows
}

func stCtorEdit(sb *strings.Builder, d storage.DiskView, dr *storage.Draft, i int, cb func(string) string) (string, [][][2]string) {
	p := dr.Parts[i]
	is := strconv.Itoa(i)
	fmt.Fprintf(sb, "\n\n%s <b>%s</b> · %s", partColor(i), dr.Label(i), storage.Human(p.MiB<<20))
	step := storage.DraftStepMiB(d.Size, p.Role)
	g := func(sign string, v uint64) btn {
		return btn{map[string]string{"-": "➖ −", "+": "➕ +"}[sign] + stShort(v), cb("g:" + is + ":" + strings.TrimPrefix(sign, "+") + strconv.FormatUint(v, 10))}
	}
	rows := [][][2]string{{g("-", step), g("+", step)}}
	if p.Role != storage.RoleSwap && d.Size > 8<<30 {
		rows = append(rows, []btn{g("-", step*4), g("+", step*4)})
	}
	if p.Role == storage.RoleData {
		fmt.Fprintf(sb, "\nФС: <b>%s</b>\n%s", stFSLabel(p.FS, false), stFSHint)
		rows = append(rows, []btn{{"ФС: " + stFSLabel(p.FS, false) + " → " + stFSLabel(storage.DataFSNext(p.FS), false), cb("f:" + is)}})
	} else {
		if p.Role == storage.RoleSwap {
			sb.WriteString("\nФС: swap (не меняется) · 128 МиБ – 1 ГиБ")
		} else {
			j := "с журналом"
			if !dr.ServiceJournal {
				j = "без журнала"
			}
			sb.WriteString("\nФС: ext4 " + j + " (оптимальная, тип ФС не меняется)\n" + stJournalHint)
			rows = append(rows, []btn{{"📓 Журнал: " + stOnOff(dr.ServiceJournal) + " → " + stOnOff(!dr.ServiceJournal), cb("j:" + is)}})
		}
	}
	fmt.Fprintf(sb, "\nМинимум %s · шаг %s", storage.Human(storage.DraftMinMiB(p.Role)<<20), stShort(step))
	if len(dr.Parts) > 1 {
		rows = append(rows, []btn{{"🗑 Убрать " + dr.Label(i), cb("x:" + is)}})
	}
	rows = append(rows, []btn{{"◀️ К разделам", cb("")}, {"✖️ Отмена", "sv:d:" + d.Name}})
	return sb.String(), rows
}

// stCtorConfirm — итоговый экран (и последнее подтверждение) для таблицы конструктора.
func stCtorConfirm(d storage.DiskView, final bool) (string, [][][2]string) {
	var sb strings.Builder
	sb.WriteString(stCrumb(stDiskCrumb(d), "🛠 Разметка") + "\n\n")
	if d.Protected() {
		sb.WriteString("🔒 На этом диске Entware или системные разделы — размечать нельзя.")
		return sb.String(), [][][2]string{stToDisk(d.Name)}
	}
	dr := stDraftGet(d, false)
	plan := dr.Plan()
	if len(plan) == 0 {
		return stCtor(d, "", nil)
	}
	fmt.Fprintf(&sb, "<b>Итоговая таблица</b> на <code>%s</code> (%s):\n\n%s\n\nТаблица GPT, выравнивание 4 МиБ, монтирование с noatime.", d.Dev, storage.Human(d.Size), stCtorTable(dr, plan, -1))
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
		return sb.String(), [][][2]string{{{"➡️ Продолжить", "sv:wf:" + d.Name}},
			{{"◀️ Изменить", "sv:wz:" + d.Name}, {"✖️ Отмена", "sv:d:" + d.Name}}}
	}
	sb.WriteString("\n\n🧨 <b>Последнее подтверждение: стереть ВЕСЬ диск " + d.Name + " и разметить?</b>")
	return sb.String(), [][][2]string{{{"🧨 Стереть " + d.Name + " и разметить", "sa:wd:" + d.Name}},
		{{"✖️ Отмена", "sv:d:" + d.Name}}}
}
