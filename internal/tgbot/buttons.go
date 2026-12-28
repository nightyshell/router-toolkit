package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"bytes"
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
)

// async: выполняет fn в горутине (во время работы приходят нажатия кнопок), не более одной на чат.
// fn возвращает текст экрана, кнопки, признак HTML и ошибку (ошибка дописывается в текст).
func (b *Bot) async(ctx context.Context, chat, msg int64, wait string,
	fn func(ctx context.Context, buf *bytes.Buffer) (string, [][]button, bool, error)) {
	if !b.busyTake(chat) {
		return
	}
	if msg != 0 && wait != "" {
		b.show(ctx, chat, msg, wait, nil)
	}
	bctx := context.WithoutCancel(ctx) // фоновая работа и её итоговые сообщения переживают обработчик
	go func() {
		ctx := bctx
		defer b.guardPanic(ctx, chat, "tgbot/buttons")
		defer b.busyDone(chat)
		cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		var buf bytes.Buffer
		text, rows, asHTML, err := fn(cctx, &buf)
		if err != nil {
			e := err.Error()
			if asHTML {
				e = html.EscapeString(e)
			}
			text += "\n\nОшибка: " + e
		}
		if rows == nil {
			rows = [][]button{{{"⬅️ Меню", "home:"}}}
		}
		b.showMode(ctx, chat, msg, text, rows, asHTML)
	}()
}

func (b *Bot) onButton(ctx context.Context, chat, msg int64, data string) {
	if data == updateOKData { // «✅ ОК» под уведомлением об обновлении: до adoptPanel, чтобы не трогать окно
		b.updateOK(ctx, chat, msg)
		return
	}
	kind, rest, _ := strings.Cut(data, ":")
	if kind == "ng" { // «🏠 Меню» под уведомлением администратору: само уведомление становится меню
		b.greetForget(chat, msg)
		if old := b.panelOf(chat); old > 0 && old != msg && !b.isDetached(chat, old) {
			b.deleteMsg(ctx, chat, old)
		}
		b.setPanel(chat, msg)
		b.setRoute(chat, "menu")
		b.mainMenu(ctx, chat, msg)
		return
	}
	if kind == "nm" {
		if msg > 0 && msg == b.panelOf(chat) && !b.isDetached(chat, msg) { // «🏠 Меню» в окне — то же окно
			b.setRoute(chat, "menu")
			b.mainMenu(ctx, chat, msg)
			return
		}
		b.liveMenu(ctx, chat, "", msg) // под отдельным сообщением (сессия, доступ): оно остаётся, меню — одно новое
		return
	}
	if !b.isDetached(chat, msg) {
		b.setRoute(chat, routeOf(data))
	}
	if kind == "ar" || kind == "ac" { // кнопки под сообщением о доступе: не трогаем «живое» меню
		b.accessButton(ctx, chat, msg, kind, rest)
		return
	}
	if kind == "dr" || kind == "dx" || kind == "dc" { // кнопки под сообщением о доступе для отладки
		b.debugButton(ctx, chat, msg, kind)
		return
	}
	if kind == "dm" { // «Скрыть сейчас» под присланной картинкой/файлом с паролем: убрать это сообщение
		b.deleteMsg(ctx, chat, msg)
		return
	}
	if b.isDetached(chat, msg) {
		// Нажатие под отдельным сообщением (сессия, доступ): оно остаётся как есть, ответ — новым сообщением.
		if old := b.panelOf(chat); old > 0 && !b.isDetached(chat, old) {
			b.deleteMsg(ctx, chat, old)
			b.setPanel(chat, 0)
		}
		msg = 0
	}
	// любое нажатие отменяет ожидание текста (нужные обработчики включают его заново)
	st := b.state(chat)
	b.mu.Lock()
	st.await = ""
	b.mu.Unlock()
	if kind != "a" && kind != "noop" {
		b.adoptPanel(ctx, chat, msg)
	}
	switch kind {
	case "m": // раздел меню (старые названия разделов — через menu.Resolve)
		rest = menu.Resolve(rest)
		st.section = rest
		if rest == menu.Remote && b.Hooks.Opens != nil { // экран-статус: открытое — в шапке
			b.remoteScreen(ctx, chat, msg)
			return
		}
		if rest == menu.Storage && b.Hooks.StorageView != nil { // накопители: свой экран-обзор
			b.storageScreen(ctx, chat, msg, "", "")
			return
		}
		if k := menu.Monitor(rest); k != "" && b.Hooks.Monitor != nil {
			b.monitorScreen(ctx, chat, msg, k, "", 0)
			return
		}
		t, rows := b.sectionScreen(rest)
		t, hideDDNS := b.sectionHeader(ctx, rest, t)
		if hideDDNS {
			rows = dropRows(rows, "dd:")
		}
		b.show(ctx, chat, msg, t, rows)
	case "nc":
		b.noticeCenter(ctx, chat, msg, rest)
	case "sv":
		b.storageScreen(ctx, chat, msg, rest, "")
	case "sa":
		b.storageAct(ctx, chat, msg, rest)
	case "rs":
		b.remoteSettings(ctx, chat, msg)
	case "rk", "rx", "rr":
		b.remoteAct(ctx, chat, msg, kind, rest)
	case "c":
		b.onCommandButton(ctx, chat, msg, rest)
	case "cx": // команда с аргументами: cx:<модуль_команда> <арг>…
		f := strings.Fields(rest)
		if len(f) > 0 {
			b.runCommand(ctx, chat, msg, f[0], f[1:])
		}
	case "iq": // быстрый вариант аргумента: iq:<номер>
		b.quickInput(ctx, chat, msg, rest)
	case "a": // ответ на вопрос: a:<token>:<choice>
		tok, choice, _ := strings.Cut(rest, ":")
		b.mu.Lock()
		ch := b.pending[tok]
		delete(b.pending, tok)
		if b.pendMsg != nil {
			b.pendMsg[tok] = msg
		}
		b.mu.Unlock()
		if ch != nil {
			ch <- choice
		}
	case "pg":
		n, _ := strconv.Atoi(rest)
		b.showPage(ctx, chat, msg, n)
	case "noop":
	case "status":
		b.sendStatus(ctx, chat, msg)
	case "home":
		b.mainMenu(ctx, chat, msg)
	case "rn":
		b.startRename(ctx, chat, msg)
	case "dv":
		b.clientsHub(ctx, chat, msg)
	case "cl":
		b.clientStep(ctx, chat, msg, rest)
	case "wl":
		b.wifiScreen(ctx, chat, msg)
	case "w":
		b.wizardButton(ctx, chat, msg, rest)
	case "dd":
		b.ddnsButton(ctx, chat, msg, rest)
	}
}

// onCommandButton — нажата кнопка команды в разделе.
func (b *Bot) onCommandButton(ctx context.Context, chat, msg int64, name string) {
	switch name {
	case "router_save": // кнопка убрана в v0.1.18: бот не меняет настройки — сохранять нечего
		b.show(ctx, chat, msg, "Кнопки «Сохранить настройки» больше нет: бот не меняет настройки роутера, сохранять нечего.",
			[][]button{menuBack(menu.Control)})
		return
	case "remote_open":
		if b.Hooks.Apps != nil {
			b.wizardOpenStart(ctx, chat, msg)
			return
		}
	case "remote_close":
		if b.Hooks.Opens != nil {
			b.wizardCloseStart(ctx, chat, msg)
			return
		}
	}
	mod, cmd, _ := strings.Cut(name, "_")
	if c, err := core.Find(mod, cmd); err == nil && c.Input != nil {
		b.askInput(ctx, chat, msg, name, c)
		return
	}
	b.runCommand(ctx, chat, msg, name, nil)
}

// askInput: команде нужен текстовый аргумент — просим прислать его сообщением и ждём.
func (b *Bot) askInput(ctx context.Context, chat, msg int64, name string, c *core.Command) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = "arg:" + name
	b.mu.Unlock()
	rows := [][]button{}
	for i, q := range c.Input.Quick {
		rows = append(rows, []button{{q, "iq:" + strconv.Itoa(i) + ":" + name}})
	}
	back := backTo(sectionOf(name))
	if back == "" {
		back = "home:"
	}
	rows = append(rows, []button{{"✖️ Отмена", back}})
	b.show(ctx, chat, msg, c.Title()+"\n\n"+c.Input.Prompt, rows)
}

func (b *Bot) quickInput(ctx context.Context, chat, msg int64, rest string) {
	idx, name, _ := strings.Cut(rest, ":")
	i, err := strconv.Atoi(idx)
	mod, cmd, _ := strings.Cut(name, "_")
	c, ferr := core.Find(mod, cmd)
	if err != nil || ferr != nil || c.Input == nil || i < 0 || i >= len(c.Input.Quick) {
		b.mainMenu(ctx, chat, msg)
		return
	}
	b.runCommand(ctx, chat, msg, name, []string{c.Input.Quick[i]})
}

// onAwaited — пользователь прислал текст, которого ждали. Ответ на ожидаемый вопрос не удаляем
// (кроме паролей).
func (b *Bot) onAwaited(ctx context.Context, chat, msgID int64, await, text string) {
	panel := b.panelOf(chat)
	kind, arg, _ := strings.Cut(await, ":")
	switch kind {
	case "rename":
		b.finishRename(ctx, chat, text)
	case "arg":
		b.runCommand(ctx, chat, panel, arg, strings.Fields(text))
	case "pkgi", "pkgr":
		b.pkgSearch(ctx, chat, panel, kind == "pkgi", text)
	case "clreg", "clname", "clrate", "clip":
		b.clientText(ctx, chat, panel, kind, arg, text)
	case "adm":
		b.deleteMsg(ctx, chat, msgID)
		b.admScreen(ctx, chat, panel, "Пришлите @ник, перешлите сообщение человека или выберите его из контактов.")
	case "dgk":
		b.debugKeyText(ctx, chat, panel, text)
	case "cpk":
		b.deleteMsg(ctx, chat, msgID) // в сообщении токен CloudPub — удаляем сразу, до проверки
		b.cloudpubSecret(ctx, chat, panel, text)
	case "ddn":
		b.deleteMsg(ctx, chat, msgID) // в сообщении пароль/токен DDNS — удаляем сразу
		b.ddnsSecret(ctx, chat, panel, arg, text)
	case "wpw":
		b.deleteMsg(ctx, chat, msgID) // в сообщении пароль — не оставляем в чате
		b.wifiPassword(ctx, chat, panel, arg, text)
	default:
		b.liveMenu(ctx, chat, "")
	}
}

// ---- выполнение команды модуля ----

// runCommand выполняет команду модуля в отдельной горутине (чтобы во время
// выполнения приходили ответы на кнопки), не более одной на чат.
// msg — экран, который редактируем (0 = новое сообщение).
func (b *Bot) runCommand(ctx context.Context, chat, msg int64, name string, args []string) {
	mod, cmd, _ := strings.Cut(name, "_")
	c, err := core.Find(mod, cmd)
	if err != nil || !c.TG {
		b.show(ctx, chat, msg, "Неизвестная команда. Откройте меню: /menu", [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	if !b.busyTake(chat) {
		if msg == 0 {
			b.sendNew(ctx, chat, "Подождите: выполняется предыдущая команда", [][]button{{{"🏠 Меню", "nm:"}}})
		}
		return
	}
	back := backTo(sectionOf(name))
	if msg > 0 {
		b.show(ctx, chat, msg, "⏳ Выполняю: "+ButtonLabel(c), nil)
	}
	bctx := context.WithoutCancel(ctx) // фоновая работа и её итоговые сообщения переживают обработчик
	go func() {
		ctx := bctx
		defer b.guardPanic(ctx, chat, "tgbot/buttons")
		defer b.busyDone(chat)
		var buf bytes.Buffer
		env := *b.Env
		env.Out = &buf
		env.TG = true
		env.Flags = &core.OutFlags{}
		ui := &tgUI{b: b, chat: chat, out: &buf, msg: msg}
		env.UI = ui
		env.Progress = b.progressFn(ctx, chat, ui)
		env.Screen = &tgScreen{b: b, chat: chat, ui: ui}
		env.SendFile = func(c context.Context, path, caption string) error { return b.SendDocumentFile(c, chat, path, caption) }
		cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		if err := core.Exec(cctx, &env, c, args); err != nil {
			if env.Flags.HTML {
				fmt.Fprintf(&buf, "\nОшибка: %s", html.EscapeString(err.Error()))
			} else {
				fmt.Fprintf(&buf, "\nОшибка: %v", err)
			}
		}
		target := msg
		if u := env.UI.(*tgUI); u.msg != 0 {
			target = u.msg
		}
		if env.Flags.OwnScreen {
			return // команда сама ведёт своё сообщение
		}
		o := resOpt{HTML: env.Flags.HTML, End: env.Flags.Log}
		var row []button
		flush := func() {
			if len(row) > 0 {
				o.Extra = append(o.Extra, row)
				row = nil
			}
		}
		for _, bt := range env.Flags.Buttons {
			row = append(row, button{bt[0], bt[1]})
			if len(row) == 2 {
				flush()
			}
		}
		flush()
		if c.Raw && env.Flags.HTML && !hasFlag(args, "--raw") {
			o.Extra = append(o.Extra, []button{{"🔎 Сырой ответ", "cx:" + name + " --raw"}})
		}
		b.showResultO(ctx, chat, target, buf.String(), back, o)
	}()
}

func hasFlag(a []string, f string) bool {
	for _, x := range a {
		if x == f {
			return true
		}
	}
	return false
}
