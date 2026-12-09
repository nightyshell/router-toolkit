// Package tgbot: главный интерфейс утилиты — Telegram-бот.
// Минимальный клиент Bot API без внешних библиотек: long polling getUpdates
// (входящие соединения не нужны — работает за серым IP), inline-кнопки меню,
// интерактивные вопросы модулей (core.UI) и подтверждения опасных действий.
// Доступ — только chat_id/user_id из белого списка.
package tgbot

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/netx"
	"github.com/OWNER/router-toolkit/internal/tgapi"
	"github.com/OWNER/router-toolkit/internal/tgcheck"
)

type Bot struct {
	Token   string
	Allowed map[int64]bool // Telegram user ID (для лички = chat ID)
	Routes  []netx.Route
	Env     *core.Env
	APIBase string // по умолчанию https://api.telegram.org (для тестов — фейковый сервер)

	// Status — текст ответа на /status (если nil, команда отвечает кратко).
	Status func(ctx context.Context) string
	// OnReady вызывается один раз после первого успешного getUpdates (демон подтвердил связь с Telegram).
	OnReady func(route string)

	hc    *http.Client
	route netx.Route

	mu      sync.Mutex
	busy    map[int64]bool         // одна выполняемая команда на чат (RAM и порядок)
	pending map[string]chan string // token -> ответ на кнопку
	pendMsg map[string]int64       // token -> сообщение с вопросом (редактируем его)
	chats   map[int64]*chatState
	wizs    map[int64]*wizState

	Hooks Hooks
}

type message struct {
	MessageID int64 `json:"message_id"`
	From      struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Chat struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	Text string `json:"text"`
}

type update struct {
	UpdateID int64    `json:"update_id"`
	Message  *message `json:"message"`
	Callback *struct {
		ID   string `json:"id"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Message *message `json:"message"`
		Data    string   `json:"data"`
	} `json:"callback_query"`
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

func (b *Bot) api(ctx context.Context, method string, params url.Values, out any) error {
	req, _ := http.NewRequestWithContext(ctx, "POST",
		b.base()+"/bot"+b.Token+"/"+method, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := b.hc.Do(req)
	if err != nil {
		return tgapi.Scrub(b.Token, err) // url.Error содержит URL с токеном
	}
	defer resp.Body.Close()
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return tgapi.Scrub(b.Token, err)
	}
	if !env.OK {
		return fmt.Errorf("telegram: %s", env.Description)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Route — выбранный маршрут до Telegram ("" пока не выбран).
func (b *Bot) Route() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.route)
}

func (b *Bot) base() string {
	if b.APIBase != "" {
		return b.APIBase
	}
	return "https://api.telegram.org"
}

func (b *Bot) pickRoute(ctx context.Context) error {
	r, probes := tgcheck.Select(ctx, b.Routes)
	for _, p := range probes {
		log.Printf("tg probe %s", p)
	}
	if r == "" {
		return fmt.Errorf("нет маршрута до api.telegram.org")
	}
	hc, err := netx.HTTPClient(r, 70*time.Second)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.hc, b.route = hc, r
	b.mu.Unlock()
	log.Printf("tg: выбран маршрут %s", r)
	return nil
}

// Send отправляет текст (с обрезкой до лимита Telegram) и, опционально, кнопки.
func (b *Bot) Send(ctx context.Context, chat int64, text string, rows [][]button) error {
	if len(text) > 4000 {
		text = text[:4000] + "\n…(обрезано)"
	}
	if strings.TrimSpace(text) == "" {
		text = "OK"
	}
	v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text}}
	if len(rows) > 0 {
		kb, _ := json.Marshal(map[string]any{"inline_keyboard": rows})
		v.Set("reply_markup", string(kb))
	}
	return b.api(ctx, "sendMessage", v, nil)
}

// Run — основной цикл. При сетевых ошибках маршрут переизбирается с backoff.
func (b *Bot) Run(ctx context.Context) error {
	b.busy = map[int64]bool{}
	b.pending = map[string]chan string{}
	var offset int64
	readySent := false
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		if b.hc == nil && b.APIBase != "" {
			b.hc = &http.Client{Timeout: 70 * time.Second}
		}
		if b.hc == nil {
			if err := b.pickRoute(ctx); err != nil {
				log.Printf("tg: %v; повтор через %v", err, backoff)
				sleep(ctx, backoff)
				backoff = min(backoff*2, 10*time.Minute)
				continue
			}
			backoff = 5 * time.Second
		}
		var ups []update
		err := b.api(ctx, "getUpdates", url.Values{
			"offset": {strconv.FormatInt(offset, 10)}, "timeout": {"50"},
			"allowed_updates": {`["message","callback_query"]`},
		}, &ups)
		if err != nil {
			log.Printf("tg getUpdates: %v", err)
			b.hc = nil
			sleep(ctx, 3*time.Second)
			continue
		}
		if !readySent {
			readySent = true
			if b.OnReady != nil {
				r := b.Route()
				if r == "" {
					r = "direct"
				}
				b.OnReady(r)
			}
		}
		for _, u := range ups {
			offset = u.UpdateID + 1
			b.dispatch(ctx, u)
		}
	}
	return ctx.Err()
}

func (b *Bot) dispatch(ctx context.Context, u update) {
	switch {
	case u.Message != nil:
		if !b.Allowed[u.Message.From.ID] {
			log.Printf("tg: отклонён user %d", u.Message.From.ID)
			return
		}
		b.onText(ctx, u.Message.Chat.ID, u.Message.Text)
	case u.Callback != nil:
		cb := u.Callback
		b.answer(ctx, cb.ID, "") // всегда отвечаем, иначе у пользователя крутится «часики»
		if !b.Allowed[cb.From.ID] || cb.Message == nil {
			return
		}
		b.onButton(ctx, cb.Message.Chat.ID, cb.Message.MessageID, cb.Data)
	}
}

// Меню строится из Command.Menu всех модулей: разделы = кнопки главного меню.
func menus() map[string][]string {
	m := map[string][]string{}
	for _, mod := range core.Modules() {
		for _, c := range mod.Commands() {
			if c.TG && c.Menu != "" {
				m[c.Menu] = append(m[c.Menu], mod.Name()+"_"+c.Name)
			}
		}
	}
	return m
}

// mainMenu: msg=0 — новое сообщение (/start, /menu), иначе редактируем экран.
func (b *Bot) mainMenu(ctx context.Context, chat, msg int64) {
	t, rows := b.menuScreen()
	b.show(ctx, chat, msg, t, rows)
}

func (b *Bot) statusText(ctx context.Context) string {
	if b.Status != nil {
		return b.Status(ctx)
	}
	return "rtk работает"
}

func (b *Bot) sendStatus(ctx context.Context, chat, msg int64) {
	b.show(ctx, chat, msg, b.statusText(ctx), [][]button{{{"⬅️ Меню", "home:"}}})
}

func (b *Bot) onText(ctx context.Context, chat int64, text string) {
	st := b.state(chat)
	b.mu.Lock()
	await := st.await
	b.mu.Unlock()
	if await == "rename" && !strings.HasPrefix(strings.TrimSpace(text), "/") {
		b.finishRename(ctx, chat, text)
		return
	}
	f := strings.Fields(text)
	if len(f) == 0 || !strings.HasPrefix(f[0], "/") {
		b.mainMenu(ctx, chat, 0)
		return
	}
	name := strings.TrimPrefix(strings.SplitN(f[0], "@", 2)[0], "/")
	switch name {
	case "start", "menu":
		b.mainMenu(ctx, chat, 0)
		return
	case "status":
		b.sendStatus(ctx, chat, 0)
		return
	case "help":
		var sb strings.Builder
		for _, m := range core.Modules() {
			for _, c := range m.Commands() {
				if c.TG {
					fmt.Fprintf(&sb, "/%s_%s — %s\n", m.Name(), c.Name, c.Help)
				}
			}
		}
		b.showResult(ctx, chat, 0, sb.String(), "")
		return
	}
	b.runCommand(ctx, chat, 0, name, f[1:])
}

func (b *Bot) onButton(ctx context.Context, chat, msg int64, data string) {
	kind, rest, _ := strings.Cut(data, ":")
	if kind != "rn" { // любое другое нажатие отменяет ожидание текста для переименования
		st := b.state(chat)
		b.mu.Lock()
		st.await = ""
		b.mu.Unlock()
	}
	switch kind {
	case "m": // раздел меню
		b.state(chat).section = rest
		t, rows := b.sectionScreen(rest)
		b.show(ctx, chat, msg, t, rows)
	case "c":
		b.onCommandButton(ctx, chat, msg, rest)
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
	case "w":
		b.wizardButton(ctx, chat, msg, rest)
	}
}

// sectionOf — раздел меню команды "mod_cmd" (для кнопки «◀ Назад»).
func sectionOf(name string) string {
	for sec, keys := range menus() {
		for _, k := range keys {
			if k == name {
				return sec
			}
		}
	}
	return ""
}

func backTo(sec string) string {
	if sec == "" {
		return ""
	}
	return "m:" + sec
}

// onCommandButton — нажата кнопка команды в разделе.
func (b *Bot) onCommandButton(ctx context.Context, chat, msg int64, name string) {
	switch name {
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
	b.runCommand(ctx, chat, msg, name, nil)
}

// runCommand выполняет команду модуля в отдельной горутине (чтобы во время
// выполнения приходили ответы на кнопки), не более одной на чат.
// msg — экран, который редактируем (0 = команда из текста, новое сообщение).
func (b *Bot) runCommand(ctx context.Context, chat, msg int64, name string, args []string) {
	mod, cmd, _ := strings.Cut(name, "_")
	c, err := core.Find(mod, cmd)
	if err != nil || !c.TG {
		b.show(ctx, chat, msg, "Неизвестная команда, см. /help", [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	b.mu.Lock()
	if b.busy[chat] {
		b.mu.Unlock()
		if msg == 0 {
			b.sendNew(ctx, chat, "Подождите: выполняется предыдущая команда", nil)
		}
		return
	}
	b.busy[chat] = true
	b.mu.Unlock()
	back := backTo(sectionOf(name))
	if msg != 0 {
		b.show(ctx, chat, msg, "⏳ Выполняю: "+ButtonLabel(c), nil)
	}
	go func() {
		defer func() { b.mu.Lock(); delete(b.busy, chat); b.mu.Unlock() }()
		var buf bytes.Buffer
		env := *b.Env
		env.Out = &buf
		env.TG = true
		env.UI = &tgUI{b: b, chat: chat, out: &buf, msg: msg}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		if err := core.Exec(cctx, &env, c, args); err != nil {
			fmt.Fprintf(&buf, "\nОшибка: %v", err)
		}
		target := msg
		if u := env.UI.(*tgUI); u.msg != 0 {
			target = u.msg
		}
		b.showResult(ctx, chat, target, buf.String(), back)
	}()
}

// tgUI реализует core.UI кнопками.
type tgUI struct {
	b    *Bot
	chat int64
	out  *bytes.Buffer
	msg  int64 // экран, который редактируем
}

func (u *tgUI) ask(ctx context.Context, text string, opts []core.Choice) (string, error) {
	tokB := make([]byte, 4)
	rand.Read(tokB)
	tok := hex.EncodeToString(tokB)
	ch := make(chan string, 1)
	u.b.mu.Lock()
	u.b.pending[tok] = ch
	u.b.mu.Unlock()
	defer func() { u.b.mu.Lock(); delete(u.b.pending, tok); u.b.mu.Unlock() }()

	// накопленный вывод показываем вместе с вопросом
	if u.out.Len() > 0 {
		text = u.out.String() + "\n" + text
		u.out.Reset()
	}
	var rows [][]button
	for i, o := range opts {
		lbl := o.Label
		if o.Danger {
			lbl = "⚠️ " + lbl
		}
		rows = append(rows, []button{{lbl, "a:" + tok + ":" + strconv.Itoa(i)}})
		if o.Detail != "" {
			text += fmt.Sprintf("\n%d) %s — %s", i+1, o.Label, o.Detail)
		}
	}
	rows = append(rows, []button{{"✖️ Отмена", "a:" + tok + ":x"}})
	id := u.b.show(ctx, u.chat, u.msg, text, rows)
	if id == 0 {
		return "", core.ErrCancelled
	}
	u.msg = id
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(10 * time.Minute):
		return "", core.ErrCancelled
	case a := <-ch:
		i, err := strconv.Atoi(a)
		if err != nil || i < 0 || i >= len(opts) {
			return "", core.ErrCancelled
		}
		return opts[i].ID, nil
	}
}

func (u *tgUI) Choose(ctx context.Context, prompt string, opts []core.Choice) (string, error) {
	return u.ask(ctx, prompt, opts)
}

// Confirm — отдельный шаг с явной кнопкой, на которой написано, что будет сделано.
func (u *tgUI) Confirm(ctx context.Context, prompt, token string) (bool, error) {
	id, err := u.ask(ctx, prompt, []core.Choice{{ID: "yes", Label: "Да, выполнить для " + token, Danger: true}})
	if err != nil {
		return false, nil
	}
	return id == "yes", nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
