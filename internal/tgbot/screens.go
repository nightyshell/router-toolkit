package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"bytes"
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/textx"
)

// Мастера раздела «Для опытных» и «Приложения»: интерфейсы, установка и удаление пакетов.
// Все тексты — человеческие: без команд CLI и служебных пометок.

func menuBack(sec string) []button {
	return []button{{"◀️ Назад", "m:" + sec}, {"⬅️ Меню", "home:"}}
}

func iconUp(up bool) string {
	if up {
		return "🟢"
	}
	return "⚪️"
}

func (b *Bot) wizardMore(ctx context.Context, chat, msg int64, step, arg string) {
	switch step {
	case "adm", "adq", "adi", "ady", "adc", "adf", "ads", "ado", "add", "adr", "adt", "aiv", "ait", "aix", "aik", "ain", "adu", "arq", "aip", "atd":
		b.admStep(ctx, chat, msg, step, arg)
	case "xg", "xgo", "xgs", "xgc", "xk", "xka", "xkd":
		b.debugStep(ctx, chat, msg, step, arg)
	case "cp", "cpr", "cpd", "cpy":
		b.cloudpubStep(ctx, chat, msg, step)
	case "iu", "id":
		b.ifaceStart(ctx, chat, msg, step == "iu")
	case "ip":
		b.ifacePick(ctx, chat, msg, arg)
	case "ic":
		b.ifaceGo(ctx, chat, msg, arg)
	case "pi", "pr":
		b.pkgAsk(ctx, chat, msg, step == "pi")
	case "pp":
		b.pkgPick(ctx, chat, msg, arg)
	case "pc":
		b.pkgGo(ctx, chat, msg, arg)
	case "ka":
		b.catalogScreen(ctx, chat, msg)
	case "kp":
		b.catalogPick(ctx, chat, msg, arg)
	case "dp", "dd", "dn", "db", "dg": // кнопки старого списка «Устройства» (до v0.1.20) — открываем «Списки клиентов»
		b.clientsHub(ctx, chat, msg)
	case "wn", "wo", "ws", "wsc", "wq", "wqc", "wi", "wic", "wp", "wy":
		b.wifiStep(ctx, chat, msg, step, arg)
	case "mon": // карточка монитора: mon:<sys|traf|wifi>:<режим>:<сколько>
		f := strings.SplitN(arg, ":", 3)
		for len(f) < 3 {
			f = append(f, "")
		}
		n, _ := strconv.Atoi(f[2])
		b.monitorScreen(ctx, chat, msg, f[0], f[1], n)
	case "su", "suy", "suc":
		b.updateStep(ctx, chat, msg, step, arg)
	case "nf", "nt", "nq":
		b.notifyStep(ctx, chat, msg, step, arg)
	}
}

// ---------- интерфейсы ----------

const advSection = menu.Net

func (b *Bot) ifaceStart(ctx context.Context, chat, msg int64, up bool) {
	if b.Hooks.Ifaces == nil || b.Hooks.IfaceSet == nil {
		b.show(ctx, chat, msg, "Недоступно на этом роутере.", [][]button{menuBack(advSection)})
		return
	}
	all, err := b.Hooks.Ifaces(ctx)
	if err != nil {
		b.show(ctx, chat, msg, "Не удалось получить список интерфейсов: "+err.Error(), [][]button{menuBack(advSection)})
		return
	}
	w := b.wiz(chat)
	w.ifs, w.ifUp = nil, up
	for _, f := range all {
		if f.Up != up { // включать — только выключенные, выключать — только включённые
			w.ifs = append(w.ifs, f)
		}
	}
	title := "⛔️ Выключить интерфейс"
	if up {
		title = "🔌 Включить интерфейс"
	}
	if len(w.ifs) == 0 {
		word := "включённых"
		if up {
			word = "выключенных"
		}
		b.show(ctx, chat, msg, title+"\n\nСейчас нет "+word+" интерфейсов.", [][]button{menuBack(advSection)})
		return
	}
	var rows [][]button
	for i, f := range w.ifs {
		lbl := iconUp(f.Up) + " " + f.Title
		if f.Warn != "" && !up {
			lbl += " ⚠️"
		}
		rows = append(rows, []button{{textx.TruncRunes(lbl, 34), "w:ip:" + strconv.Itoa(i)}})
	}
	rows = append(rows, menuBack(advSection))
	hint := "Выберите интерфейс. Показаны только включённые."
	if up {
		hint = "Выберите интерфейс. Показаны только выключенные."
	}
	if !up {
		hint += "\n⚠️ — интерфейс важен для связи: его выключение может отрезать роутер."
	}
	b.show(ctx, chat, msg, title+"\n\n"+hint, rows)
}

func (b *Bot) pickIface(chat int64, arg string) (IfaceInfo, int, bool) {
	w := b.wiz(chat)
	i, err := strconv.Atoi(arg)
	if err != nil || i < 0 || i >= len(w.ifs) {
		return IfaceInfo{}, 0, false
	}
	return w.ifs[i], i, true
}

func (b *Bot) ifacePick(ctx context.Context, chat, msg int64, arg string) {
	f, i, ok := b.pickIface(chat, arg)
	if !ok {
		b.ifaceStart(ctx, chat, msg, b.wiz(chat).ifUp)
		return
	}
	up := b.wiz(chat).ifUp
	var sb strings.Builder
	if up {
		fmt.Fprintf(&sb, "Включить интерфейс «%s»?\n", f.Title)
	} else {
		fmt.Fprintf(&sb, "Выключить интерфейс «%s»?\n", f.Title)
	}
	if f.Type != "" || f.Addr != "" {
		fmt.Fprintf(&sb, "\n%s %s\n", f.Type, f.Addr)
	}
	back := "w:iu:"
	yes := "✅ Да, включить"
	if !up {
		back = "w:id:"
		yes = "✅ Да, выключить"
		sb.WriteString("\nУстройства и службы, которые им пользуются, потеряют связь.")
	}
	step := ":2"
	if f.Warn != "" && !up {
		fmt.Fprintf(&sb, "\n\n⚠️ Внимание: %s", f.Warn)
		yes = "⚠️ Понимаю, продолжить"
		step = ":1"
	}
	b.show(ctx, chat, msg, sb.String(), [][]button{
		{{yes, "w:ic:" + strconv.Itoa(i) + step}},
		{{"✖️ Отмена", back}},
	})
}

// ifaceGo: шаг :1 — второе подтверждение для опасных, :2 — выполнить.
func (b *Bot) ifaceGo(ctx context.Context, chat, msg int64, arg string) {
	idx, step, _ := strings.Cut(arg, ":")
	f, _, ok := b.pickIface(chat, idx)
	if !ok {
		b.ifaceStart(ctx, chat, msg, b.wiz(chat).ifUp)
		return
	}
	up := b.wiz(chat).ifUp
	if step == "1" && !up {
		b.show(ctx, chat, msg, fmt.Sprintf("🛑 Точно выключить «%s»?\n\n%s.\n\nПосле этого бот может перестать отвечать, а на роутер нельзя будет зайти. Вернуть можно будет только с компьютера в веб-интерфейсе или перезагрузкой роутера.", f.Title, capFirst(f.Warn)),
			[][]button{{{"🛑 Да, я понимаю риск", "w:ic:" + idx + ":2"}}, {{"✖️ Отмена", "w:id:"}}})
		return
	}
	if step != "2" {
		return
	}
	b.async(ctx, chat, msg, "⏳ Выполняю…", func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		err := b.Hooks.IfaceSet(c, f.ID, up)
		word := "выключен"
		if up {
			word = "включён"
		}
		if err != nil {
			return fmt.Sprintf("Не удалось изменить интерфейс «%s»", f.Title), nil, false, err
		}
		return fmt.Sprintf("✅ Интерфейс «%s» %s.", f.Title, word), [][]button{menuBack(advSection)}, false, nil
	})
}

func capFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// ---------- пакеты ----------

const appsSection = menu.Apps

func (b *Bot) pkgAsk(ctx context.Context, chat, msg int64, install bool) {
	st := b.state(chat)
	w := b.wiz(chat)
	w.pkgInst = install
	b.mu.Lock()
	if install {
		st.await = "pkgi"
	} else {
		st.await = "pkgr"
	}
	b.mu.Unlock()
	t := "🔎 Установка пакета\n\nПришлите сообщением часть названия, например: curl"
	if !install {
		t = "🗑 Удаление пакета\n\nПришлите сообщением часть названия установленного пакета, например: curl"
	}
	b.show(ctx, chat, msg, t, [][]button{{{"✖️ Отмена", "m:" + appsSection}}})
}

func (b *Bot) pkgSearch(ctx context.Context, chat, msg int64, install bool, text string) {
	q := strings.TrimSpace(textx.CleanLine(text))
	w := b.wiz(chat)
	w.pkgInst = install
	hook := b.Hooks.PkgFind
	if !install {
		hook = b.Hooks.PkgInstalled
	}
	if hook == nil {
		b.show(ctx, chat, msg, "Недоступно на этом роутере.", [][]button{menuBack(appsSection)})
		return
	}
	retry := "w:pi:"
	if !install {
		retry = "w:pr:"
	}
	b.async(ctx, chat, msg, "⏳ Ищу…", func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		list, err := hook(c, q)
		if err != nil {
			return "Не получилось найти пакеты", [][]button{{{"🔁 Ещё раз", retry}}, menuBack(appsSection)}, false, err
		}
		if len(list) == 0 {
			t := fmt.Sprintf("По запросу «%s» ничего не найдено.", q)
			rows := [][]button{{{"🔁 Другой запрос", retry}}}
			if install {
				t += "\nВозможно, списки пакетов давно не обновлялись."
				rows = append(rows, []button{{"🔄 Обновить списки пакетов", "c:pkg_update"}})
			}
			return t, append(rows, menuBack(appsSection)), false, nil
		}
		w.pkgs = list
		var rows [][]button
		for i, p := range list {
			lbl := p.Name
			if p.Version != "" {
				lbl += " " + p.Version
			}
			rows = append(rows, []button{{textx.TruncRunes(lbl, 36), "w:pp:" + strconv.Itoa(i)}})
		}
		rows = append(rows, []button{{"🔁 Другой запрос", retry}}, menuBack(appsSection))
		verb := "Найдено"
		if !install {
			verb = "Установлено"
		}
		return fmt.Sprintf("%s пакетов: %d. Выберите пакет.", verb, len(list)), rows, false, nil
	})
}

func (b *Bot) pkgPick(ctx context.Context, chat, msg int64, arg string) {
	w := b.wiz(chat)
	i, err := strconv.Atoi(arg)
	if err != nil || i < 0 || i >= len(w.pkgs) {
		b.show(ctx, chat, msg, "Выбор устарел, начните заново.", [][]button{menuBack(appsSection)})
		return
	}
	p := w.pkgs[i]
	var t string
	var yes button
	if w.pkgInst {
		t = fmt.Sprintf("Установить пакет «%s»", p.Name)
		if p.Version != "" {
			t += " версии " + p.Version
		}
		t += "?"
		if p.Desc != "" {
			t += "\n\n" + p.Desc
		}
		t += "\n\nПакет будет загружен из интернета и поставлен на флешку (Entware)."
		yes = button{"✅ Да, установить", "w:pc:" + arg}
	} else {
		t = fmt.Sprintf("Удалить пакет «%s»?\n\nПриложения, которым он нужен, перестанут работать.", p.Name)
		yes = button{"✅ Да, удалить", "w:pc:" + arg}
	}
	b.show(ctx, chat, msg, t, [][]button{{yes}, {{"✖️ Отмена", "m:" + appsSection}}})
}

func (b *Bot) pkgGo(ctx context.Context, chat, msg int64, arg string) {
	w := b.wiz(chat)
	i, err := strconv.Atoi(arg)
	if err != nil || i < 0 || i >= len(w.pkgs) || b.Hooks.PkgDo == nil {
		b.show(ctx, chat, msg, "Выбор устарел, начните заново.", [][]button{menuBack(appsSection)})
		return
	}
	p, install := w.pkgs[i], w.pkgInst
	b.async(ctx, chat, msg, "⏳ Выполняю, это может занять несколько минут…", func(c context.Context, buf *bytes.Buffer) (string, [][]button, bool, error) {
		err := b.Hooks.PkgDo(c, install, p.Name, buf)
		tail := textx.CleanCLI(buf.String())
		if r := []rune(tail); len(r) > 1500 {
			tail = "…" + string(r[len(r)-1500:])
		}
		verb := "установлен"
		if !install {
			verb = "удалён"
		}
		rows := [][]button{menuBack(appsSection)}
		if err != nil {
			return fmt.Sprintf("Пакет «%s» не %s.\n\n%s", p.Name, verb, tail), rows, false, err
		}
		return fmt.Sprintf("✅ Пакет «%s» %s.\n\n%s", p.Name, verb, tail), rows, false, nil
	})
}

func (b *Bot) catalogScreen(ctx context.Context, chat, msg int64) {
	if b.Hooks.PkgCatalog == nil {
		b.show(ctx, chat, msg, "Недоступно на этом роутере.", [][]button{menuBack(appsSection)})
		return
	}
	b.async(ctx, chat, msg, "⏳ Проверяю, что установлено…", func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		list := b.Hooks.PkgCatalog(c)
		w := b.wiz(chat)
		w.pkgs = list
		var rows [][]button
		for i, p := range list {
			mark := "○"
			if p.Installed {
				mark = "✅"
			}
			rows = append(rows, []button{{mark + " " + p.Name, "w:kp:" + strconv.Itoa(i)}})
		}
		rows = append(rows, menuBack(appsSection))
		return "⭐ Популярные приложения\n\n✅ — установлено, ○ — не установлено.\nПакеты берутся из подключённых репозиториев Entware; сторонних проектов там может не быть.", rows, false, nil
	})
}

func (b *Bot) catalogPick(ctx context.Context, chat, msg int64, arg string) {
	w := b.wiz(chat)
	i, err := strconv.Atoi(arg)
	if err != nil || i < 0 || i >= len(w.pkgs) {
		b.catalogScreen(ctx, chat, msg)
		return
	}
	p := w.pkgs[i]
	if p.Installed {
		w.pkgInst = false
		b.pkgPick(ctx, chat, msg, arg)
		return
	}
	if b.Hooks.PkgFind == nil {
		return
	}
	b.async(ctx, chat, msg, "⏳ Ищу пакет в репозиториях…", func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		found, err := b.Hooks.PkgFind(c, p.Name)
		if err != nil {
			return "Не получилось проверить репозитории", [][]button{menuBack(appsSection)}, false, err
		}
		for _, f := range found {
			if strings.EqualFold(f.Name, p.Name) {
				w.pkgs[i].Version, w.pkgs[i].Desc = f.Version, f.Desc
				w.pkgInst = true
				// переиспользуем экран подтверждения
				var t string
				t = fmt.Sprintf("Установить «%s»", f.Name)
				if f.Version != "" {
					t += " версии " + f.Version
				}
				t += "?\n\nПакет будет загружен из интернета и поставлен на флешку (Entware)."
				return t, [][]button{{{"✅ Да, установить", "w:pc:" + arg}}, {{"✖️ Отмена", "w:ka:"}}}, false, nil
			}
		}
		return fmt.Sprintf("Пакета «%s» нет в подключённых репозиториях Entware.\n\nСначала нужно подключить репозиторий этого проекта (инструкция — на странице проекта), затем повторить. Списки пакетов можно обновить в разделе «Приложения».", p.Name),
			[][]button{{{"🔄 Обновить списки пакетов", "c:pkg_update"}}, {{"◀ Назад", "w:ka:"}}}, false, nil
	})
}

// htmlEsc — короткий псевдоним для экранирования.
func htmlEsc(s string) string { return html.EscapeString(s) }
