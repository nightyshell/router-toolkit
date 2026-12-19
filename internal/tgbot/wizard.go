package tgbot

import (
	"bytes"
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/tz"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// Мастера «Открыть доступ» и «Закрыть доступ» и переименование роутера.
// Состояние мастера — в памяти, по одному на чат.

type wizState struct {
	app     string
	hours   int
	method  string // tunnel | port
	white   bool
	ipText  string
	opens   []OpenAccess
	running bool

	ifs       []IfaceInfo
	ifUp      bool // мастер интерфейсов: true = включаем
	pkgs      []PkgInfo
	pkgInst   bool // true = ставим, false = удаляем
	pkgBack   string
	devs      []Device
	clSec     string // последняя открытая секция списка клиентов: u | r | b
	clPage    int
	clShowOff bool // «Клиенты не в сети» включено
	clInSet   bool // открыт экран настроек клиента (кнопки «назад» ведут туда)
	copts     ClientOpts
	coptsMAC  string
	pick      []PickOpt
	pickKind  string // pol | sch: чьи варианты сейчас на экране
	wifis     []WifiNet
	pendPW    string
	pendNet   int
	secretMsg int64
}

func (b *Bot) wiz(chat int64) *wizState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wizs == nil {
		b.wizs = map[int64]*wizState{}
	}
	w := b.wizs[chat]
	if w == nil {
		w = &wizState{}
		b.wizs[chat] = w
	}
	return w
}

func appByID(list []AppInfo, id string) (AppInfo, bool) {
	for _, a := range list {
		if a.ID == id {
			return a, true
		}
	}
	return AppInfo{}, false
}

// ---------- Открыть доступ ----------

func (b *Bot) wizardOpenStart(ctx context.Context, chat, msg int64) {
	apps := b.Hooks.Apps()
	w := b.wiz(chat)
	*w = wizState{}
	var rows [][]button
	for _, a := range apps {
		mark := "○"
		if a.Running {
			mark = "▶"
		}
		lbl := textx.TruncRunes(fmt.Sprintf("%s %s", mark, a.Name), labelMax+4)
		rows = append(rows, []button{{lbl, "w:oa:" + a.ID}})
	}
	rows = append(rows, []button{{"◀ Назад", "m:" + menu.Remote}, {"⬅️ Меню", "home:"}})
	b.show(ctx, chat, msg, "🔓 Открыть доступ\n\nВыберите приложение (▶ — запущено, ○ — порт не слушается):", rows)
}

func (b *Bot) wizardButton(ctx context.Context, chat, msg int64, rest string) {
	step, arg, _ := strings.Cut(rest, ":")
	w := b.wiz(chat)
	switch step {
	case "oa": // выбрано приложение
		a, ok := appByID(b.Hooks.Apps(), arg)
		if !ok {
			b.show(ctx, chat, msg, "Приложение не найдено", [][]button{{{"⬅️ Меню", "home:"}}})
			return
		}
		w.app = a.ID
		rows := [][]button{{
			{"1 час", "w:oh:1"}, {"3 часа", "w:oh:3"}, {"24 часа", "w:oh:24"},
		}, {{"◀ Назад", "c:remote_open"}, {"⬅️ Меню", "home:"}}}
		b.show(ctx, chat, msg, fmt.Sprintf("🔓 %s\n\nНа какой срок открыть доступ?", a.Name), rows)
	case "oh": // срок
		h, _ := strconv.Atoi(arg)
		if h != 1 && h != 3 && h != 24 {
			return
		}
		w.hours = h
		white, txt := false, ""
		if b.Hooks.IPKind != nil {
			white, txt = b.Hooks.IPKind(ctx)
		}
		w.white, w.ipText = white, txt
		a, _ := appByID(b.Hooks.Apps(), w.app)
		var row []button
		row = append(row, button{"🌐 Туннель", "w:om:tunnel"})
		if white {
			row = append(row, button{"🔌 Порт на WAN", "w:om:port"})
		}
		note := "Серый IP: доступен только туннель."
		if white {
			note = "Белый IP: можно открыть порт на WAN или использовать туннель."
		}
		if !a.HTTP {
			note += "\nДля SSH туннель пока не поддержан."
		}
		rows := [][]button{row, {{"◀ Назад", "w:oa:" + w.app}, {"⬅️ Меню", "home:"}}}
		b.show(ctx, chat, msg, fmt.Sprintf("🔓 %s, %d ч\n\n%s\n%s\n\nВыберите способ:", a.Name, h, txt, note), rows)
	case "om": // способ
		if arg != "tunnel" && arg != "port" {
			return
		}
		if arg == "port" && !w.white {
			return
		}
		w.method = arg
		a, _ := appByID(b.Hooks.Apps(), w.app)
		how := "туннель"
		if arg == "port" {
			how = "порт на WAN"
		}
		rows := [][]button{
			{{"⚠️ Да, открыть", "w:oc:yes"}},
			{{"◀ Назад", "w:oh:" + strconv.Itoa(w.hours)}, {"✖️ Отмена", "m:" + menu.Remote}},
		}
		b.show(ctx, chat, msg, fmt.Sprintf("Подтвердите:\n\nПриложение: %s\nСрок: %d ч\nСпособ: %s", a.Name, w.hours, how), rows)
	case "oc":
		if arg != "yes" || w.app == "" || w.method == "" {
			return
		}
		b.runWizardOpen(ctx, chat, msg, *w)
	case "cl": // закрыть: выбран доступ
		b.wizardClosePick(ctx, chat, msg, arg)
	case "cc": // закрыть: подтверждено
		b.wizardCloseDo(ctx, chat, msg, arg)
	default:
		b.wizardMore(ctx, chat, msg, step, arg)
	}
}

// runWizardOpen выполняет remote open с выбранными параметрами (подтверждение уже получено кнопкой).
func (b *Bot) runWizardOpen(ctx context.Context, chat, msg int64, w wizState) {
	c, err := core.Find("remote", "open")
	if err != nil {
		b.show(ctx, chat, msg, "Модуль remote недоступен", nil)
		return
	}
	if !b.busyTake(chat) {
		return
	}
	b.show(ctx, chat, msg, "⏳ Открываю доступ…", nil)
	bctx := context.WithoutCancel(ctx) // фоновая работа и её итоговые сообщения переживают обработчик
	go func() {
		ctx := bctx
		defer b.guardPanic(ctx, chat, "tgbot/wizard")
		defer b.busyDone(chat)
		var buf bytes.Buffer
		env := *b.Env
		env.Out = &buf
		env.TG = true
		ui := &tgUI{b: b, chat: chat, out: &buf, msg: msg}
		env.UI = ui
		env.Progress = b.progressFn(ctx, chat, ui)
		env.Screen = &tgScreen{b: b, chat: chat, ui: ui}
		env.Flags = &core.OutFlags{}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		args := []string{w.app, strconv.Itoa(w.hours), "--" + w.method}
		if err := c.Run(cctx, &env, args); err != nil { // подтверждение уже было кнопкой мастера
			fmt.Fprintf(&buf, "\nОшибка: %v", err)
		}
		target := msg
		if ui.msg != 0 {
			target = ui.msg
		}
		if env.Flags != nil && env.Flags.OwnScreen {
			return // команда сама ведёт своё сообщение (кнопки доступа) — не затираем его итогом
		}
		b.showResult(ctx, chat, target, buf.String(), "m:"+menu.Remote)
	}()
}

// ---------- Закрыть доступ ----------

func (b *Bot) wizardCloseStart(ctx context.Context, chat, msg int64) {
	opens := b.Hooks.Opens()
	w := b.wiz(chat)
	w.opens = opens
	if len(opens) == 0 {
		b.show(ctx, chat, msg, "Открытых доступов нет.", [][]button{{{"◀ Назад", "m:" + menu.Remote}, {"⬅️ Меню", "home:"}}})
		return
	}
	var rows [][]button
	for i, o := range opens {
		lbl := textx.TruncRunes(fmt.Sprintf("%s — %s", o.Title, o.Kind), 40)
		rows = append(rows, []button{{lbl, "w:cl:" + strconv.Itoa(i)}})
	}
	rows = append(rows, []button{{"◀ Назад", "m:" + menu.Remote}, {"⬅️ Меню", "home:"}})
	b.show(ctx, chat, msg, "🔒 Закрыть доступ\n\nВыберите, что закрыть:", rows)
}

func (b *Bot) wizardClosePick(ctx context.Context, chat, msg int64, arg string) {
	i, err := strconv.Atoi(arg)
	w := b.wiz(chat)
	if err != nil || i < 0 || i >= len(w.opens) {
		b.wizardCloseStart(ctx, chat, msg)
		return
	}
	o := w.opens[i]
	txt := fmt.Sprintf("Закрыть доступ?\n\n%s — %s\n%s", o.Title, o.Kind, o.Detail)
	if !o.Expires.IsZero() {
		txt += "\nДействует до " + tz.LabelDate(o.Expires)
	}
	rows := [][]button{
		{{"⚠️ Да, закрыть", "w:cc:" + o.App}},
		{{"◀ Назад", "c:remote_close"}, {"⬅️ Меню", "home:"}},
	}
	b.show(ctx, chat, msg, txt, rows)
}

func (b *Bot) wizardCloseDo(ctx context.Context, chat, msg int64, app string) {
	c, err := core.Find("remote", "close")
	if err != nil || app == "" {
		return
	}
	var buf bytes.Buffer
	env := *b.Env
	env.Out = &buf
	env.TG = true
	env.UI = core.NoUI{}
	if err := c.Run(ctx, &env, []string{app}); err != nil {
		fmt.Fprintf(&buf, "\nОшибка: %v", err)
	}
	b.showResult(ctx, chat, msg, buf.String(), "m:"+menu.Remote)
}

// ---------- Имя роутера ----------

func (b *Bot) startRename(ctx context.Context, chat, msg int64) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = "rename"
	b.mu.Unlock()
	cur := ""
	if b.Env != nil && b.Env.Cfg != nil {
		cur = b.Env.Cfg.Str("router.name", "")
	}
	txt := "✏️ Имя роутера\n\nОтправьте новое имя сообщением."
	if cur != "" {
		txt += "\nСейчас: «" + cur + "»"
	}
	b.show(ctx, chat, msg, txt, [][]button{{{"✖️ Отмена", "m:📊 Система"}}})
}

func (b *Bot) finishRename(ctx context.Context, chat int64, text string) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = ""
	panel := st.panel
	b.mu.Unlock()
	name := cleanRouterName(text)
	if name == "" {
		b.show(ctx, chat, panel, "Имя пустое или состоит из недопустимых символов. Попробуйте ещё раз: Система → Имя роутера.", [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	if err := b.Hooks.Rename(name); err != nil {
		b.show(ctx, chat, panel, "Не удалось сохранить имя: "+err.Error(), [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	b.show(ctx, chat, panel, "✅ Имя роутера: «"+name+"»", [][]button{{{"⬅️ Меню", "home:"}}})
}

// cleanRouterName — backspace-символы, управляющие, невалидный UTF-8; ограничение 40 рун.
func cleanRouterName(s string) string {
	s = textx.CleanLine(s)
	s = strings.ReplaceAll(s, "#", "")
	s = strings.Join(strings.Fields(s), " ")
	if rs := []rune(s); len(rs) > 40 {
		s = string(rs[:40])
	}
	return s
}
