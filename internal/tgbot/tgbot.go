// Package tgbot: главный интерфейс утилиты — Telegram-бот.
// Минимальный клиент Bot API без внешних библиотек: long polling getUpdates
// (входящие соединения не нужны — работает за серым IP), inline-кнопки меню,
// интерактивные вопросы модулей (core.UI) и подтверждения опасных действий.
// Доступ — только chat_id/user_id из белого списка.
package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"sync/atomic"

	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"github.com/nightyshell/router-toolkit/internal/tgapi"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
)

type Bot struct {
	Token   string
	Allowed map[int64]bool // Telegram user ID (для лички = chat ID)
	Routes  []netx.Route
	// RoutesFn — если задана, список маршрутов собирается заново при каждом выборе (интерфейсы меняются).
	RoutesFn func(ctx context.Context) []netx.Route
	Env      *core.Env
	APIBase  string // по умолчанию https://api.telegram.org (для тестов — фейковый сервер)

	// Status — текст ответа на /status (если nil, команда отвечает кратко).
	Status func(ctx context.Context) string
	// OnReady вызывается один раз после первого успешного getUpdates (демон подтвердил связь с Telegram).
	OnReady func(route string)

	// StatePath — файл с id сообщений-меню (переживает перезапуск); пусто = только память.
	StatePath string
	// KBNoticeDelay — через сколько удалить служебное сообщение, снимающее старую клавиатуру (0 = 3 с, <0 = сразу).
	KBNoticeDelay time.Duration
	// SecretTTL — через сколько скрыть показанный пароль Wi-Fi (0 = 60 с, <0 = не скрывать).
	SecretTTL time.Duration

	// Username — имя бота для ссылок t.me в баннере (пусто — узнаётся через getMe при первом баннере).
	Username string
	meTried  bool

	hc     *http.Client
	route  netx.Route
	inited bool

	mu       sync.Mutex
	upd      updPause
	detached map[[2]int64]bool      // отдельные сообщения (сессия отладки, доступ): не меню, меню их не трогает
	busy     map[int64]bool         // одна выполняемая команда на чат (RAM и порядок)
	busyAt   map[int64]time.Time    // когда чат занят (зависшая команда не блокирует чат дольше busyMax)
	pending  map[string]chan string // token -> ответ на кнопку
	pendMsg  map[string]int64       // token -> сообщение с вопросом (редактируем его)
	chats    map[int64]*chatState
	wizs     map[int64]*wizState

	// администраторы бота (admins.go); amu защищает список, Allowed читается под b.mu
	amu        sync.Mutex
	admins     []adminRec
	floorInit  bool
	admPending []adminRec
	invites    []adminInvite
	inviteBad  map[int64]int64
	floorFile  int64
	admTimer   *time.Timer
	clkInit    bool
	clkWall    int64
	clkUp      int64
	wallHook   func() int64         // тесты
	upHook     func() int64         // тесты
	known      map[string]knownUser // @username (нижний регистр) → кто писал боту, только в памяти
	knownOrd   []string
	reqs       []accessReq

	Hooks Hooks
}

type tgUser struct {
	ID        int64  `json:"id"`
	SharedID  int64  `json:"user_id"` // SharedUser в users_shared: поле называется user_id, а не id
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type message struct {
	MessageID   int64  `json:"message_id"`
	From        tgUser `json:"from"`
	UsersShared *struct {
		RequestID int      `json:"request_id"`
		Users     []tgUser `json:"users"`
	} `json:"users_shared"`
	ForwardOrigin *struct {
		Type       string  `json:"type"`
		SenderUser *tgUser `json:"sender_user"`
	} `json:"forward_origin"`
	ForwardFrom *tgUser `json:"forward_from"` // старый формат (до Bot API 7.0)
	UserShared  *struct {
		RequestID int   `json:"request_id"`
		UserID    int64 `json:"user_id"`
	} `json:"user_shared"` // формат Bot API 6.5–6.x
	Contact *struct {
		PhoneNumber string `json:"phone_number"`
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		UserID      int64  `json:"user_id"`
	} `json:"contact"`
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
	Data string `json:"callback_data"` // "url:<адрес>" — кнопка-ссылка (открывает страницу, боту не приходит)
}

// CopyTextButton — кнопка Telegram «скопировать текст» (copy_text, 1–256 символов).
type CopyTextButton struct {
	Text string `json:"text"`
}

// CopyTextSafe — текст годится для copy_text (1–256 символов), иначе "" (кнопку не показываем).
func CopyTextSafe(s string) string { return textx.CopyTextSafe(s) }

// MarshalJSON: кнопка-ссылка уходит в Telegram полем url вместо callback_data; "copy:<текст>" — полем copy_text.
func (bt button) MarshalJSON() ([]byte, error) {
	if t, ok := strings.CutPrefix(bt.Data, "copy:"); ok {
		return json.Marshal(struct {
			Text     string          `json:"text"`
			CopyText *CopyTextButton `json:"copy_text,omitempty"`
		}{bt.Text, &CopyTextButton{t}})
	}
	if u, ok := strings.CutPrefix(bt.Data, "url:"); ok {
		return json.Marshal(struct {
			Text string `json:"text"`
			URL  string `json:"url"`
		}{bt.Text, u})
	}
	type plain button
	return json.Marshal(plain(bt))
}

func (b *Bot) api(ctx context.Context, method string, params url.Values, out any) error {
	req, _ := http.NewRequestWithContext(ctx, "POST",
		b.base()+"/bot"+b.Token+"/"+method, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.exec(req, out)
}

// apiFile — вызов метода с файлом (sendPhoto, sendDocument): multipart/form-data, файл в поле field.
func (b *Bot) apiFile(ctx context.Context, method string, fields url.Values, field, filename, ctype string, data []byte, out any) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, vs := range fields {
		for _, v := range vs {
			if err := mw.WriteField(k, v); err != nil {
				return err
			}
		}
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h.Set("Content-Type", ctype)
	fw, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", b.base()+"/bot"+b.Token+"/"+method, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.exec(req, out)
}

func (b *Bot) exec(req *http.Request, out any) error {
	hc := b.httpc()
	if hc == nil {
		return fmt.Errorf("telegram: нет соединения")
	}
	resp, err := hc.Do(req)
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
		return &apiError{env.Description}
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// apiError — отказ самого Telegram (ok=false), в отличие от сетевой ошибки.
type apiError struct{ desc string }

func (e *apiError) Error() string { return "telegram: " + e.desc }

// editGone — правка невозможна, потому что сообщения больше нет или его нельзя править: только тогда
// можно прислать новое. При сетевой ошибке (таймаут, нет связи) новое сообщение НЕ шлём — иначе после
// восстановления связи в чате окажутся дубли окна.
func editGone(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	d := strings.ToLower(ae.desc)
	return strings.Contains(d, "not found") || strings.Contains(d, "can't be edited") || strings.Contains(d, "message_id_invalid") ||
		strings.Contains(d, "message identifier is not specified")
}

func (b *Bot) httpc() *http.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hc
}

func (b *Bot) setHC(c *http.Client) {
	b.mu.Lock()
	b.hc = c
	b.mu.Unlock()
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
	routes := b.Routes
	if b.RoutesFn != nil { // заново: на старте системы WAN-интерфейсов ещё может не быть
		if rs := b.RoutesFn(ctx); len(rs) > 0 {
			routes = rs
		}
	}
	sctx, cancel := context.WithTimeout(ctx, pickMax.get())
	defer cancel()
	r, _ := tgcheck.Select(sctx, routes)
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

// Run — основной цикл. Не завершается, пока жив ctx: любые ошибки сети, маршрута и Telegram — повтор с
// нарастающей паузой (3 с … 5 мин), паника в итерации — в журнал и дальше.
func (b *Bot) Run(ctx context.Context) error {
	b.busy = map[int64]bool{}
	b.busyAt = map[int64]time.Time{}
	b.pending = map[string]chan string{}
	tgcheck.Trace = log.Printf
	st := &pollState{backoff: pollMin.get()}
	for ctx.Err() == nil {
		wait, hung := b.pollGuarded(ctx, st)
		if hung { // состояние брошенной итерации не трогаем: новая работает с копией
			st = &pollState{offset: st.offset, readySent: st.readySent, backoff: pollMin.get()}
			wait = pollMin.get()
		}
		if wait > 0 {
			sleep(ctx, wait)
		}
	}
	return ctx.Err()
}

// pollGuarded выполняет одну итерацию с перехватом паники и предельным временем iterMax: зависшая итерация
// отменяется (её ctx), в журнал уходят стеки горутин, цикл продолжается. Время — монотонное (скачок часов
// после NTP на таймеры не влияет).
func (b *Bot) pollGuarded(ctx context.Context, st *pollState) (wait time.Duration, hung bool) {
	ictx, cancel := context.WithCancel(ctx)
	type res struct{ wait time.Duration }
	ch := make(chan res, 1)
	go func() {
		var w time.Duration
		if err := safe.Run("цикл опроса Telegram", func() { w = b.pollOnce(ctx, ictx, st) }); err != nil {
			w = max(w, 5*time.Second)
			st.failed()
		}
		ch <- res{w}
	}()
	timer := time.NewTimer(iterMax.get())
	defer timer.Stop()
	select {
	case r := <-ch:
		cancel()
		return r.wait, false
	case <-ctx.Done():
		cancel()
		return 0, false
	case <-timer.C:
		cancel()
		buf := make([]byte, 16<<10)
		buf = buf[:runtime.Stack(buf, true)]
		log.Printf("tg: итерация опроса не завершилась за %v — отменяю и начинаю заново. Стеки горутин:\n%s", iterMax.get(), buf)
		return 0, true
	}
}

// Пределы цикла опроса (переменные — для тестов).
type limit struct{ v atomic.Int64 }

func (l *limit) get() time.Duration  { return time.Duration(l.v.Load()) }
func (l *limit) set(d time.Duration) { l.v.Store(int64(d)) }
func newLimit(d time.Duration) *limit {
	l := &limit{}
	l.set(d)
	return l
}

var (
	pollMin = newLimit(3 * time.Second)
	pollMax = newLimit(5 * time.Minute)
	pickMax = newLimit(3 * time.Minute)  // выбор маршрута целиком
	iterMax = newLimit(20 * time.Minute) // одна итерация цикла опроса; дольше — считаем зависшей и идём дальше
)

type pollState struct {
	offset    int64
	readySent bool
	backoff   time.Duration
	fails     int
}

func (s *pollState) failed() {
	s.fails++
	s.backoff = min(s.backoff*2, pollMax.get())
}

func (s *pollState) ok() { s.fails, s.backoff = 0, pollMin.get() }

// pollOnce — одна итерация: выбрать маршрут (если нет), getUpdates, обработать обновления.
// Возвращает паузу перед следующей итерацией.
//
// ctx — долгоживущий контекст демона (его получают обработчики и их горутины); ictx — контекст итерации
// (сетевые стадии), он отменяется, если итерация зависла или закончилась.
func (b *Bot) pollOnce(ctx, ictx context.Context, st *pollState) time.Duration {
	if b.httpc() == nil && b.APIBase != "" {
		b.setHC(&http.Client{Timeout: 70 * time.Second})
	}
	if b.httpc() == nil {
		if err := b.pickRoute(ictx); err != nil {
			log.Printf("tg: %v; повтор через %v", err, st.backoff)
			d := st.backoff
			st.failed()
			return d
		}
		st.ok()
	}
	if !b.inited {
		b.inited = true
		b.loadState()
		b.initTelegram(ictx)
	}
	var ups []update
	gctx, gcancel := context.WithTimeout(ictx, 90*time.Second) // long-poll 50 с + запас; зависший сокет не держит цикл
	defer gcancel()
	err := b.api(gctx, "getUpdates", url.Values{
		"offset": {strconv.FormatInt(st.offset, 10)}, "timeout": {"50"},
		"allowed_updates": {`["message","callback_query"]`},
	}, &ups)
	if err != nil {
		d := st.backoff
		log.Printf("tg getUpdates: %v (повтор через %v, подряд ошибок: %d)", err, d, st.fails+1)
		if st.fails >= 2 { // первые ошибки — обрыв long-poll, потом переизбираем маршрут
			b.setHC(nil)
		}
		st.failed()
		return d
	}
	if st.fails > 0 {
		log.Printf("tg: связь с Telegram восстановлена после %d ошибок подряд", st.fails)
	}
	st.ok()
	safe.Progress() // отмечаем прогресс только после успешного getUpdates
	if !st.readySent {
		st.readySent = true
		if b.OnReady != nil {
			r := b.Route()
			if r == "" {
				r = "direct"
			}
			safe.Run("OnReady", func() { b.OnReady(r) })
		}
	}
	for _, u := range ups {
		st.offset = u.UpdateID + 1 // подтверждаем до обработки: «ядовитое» обновление не зациклит бота
		b.dispatchGuarded(ctx, u)
	}
	return 0
}

func (b *Bot) dispatch(ctx context.Context, u update) {
	switch {
	case u.Message != nil:
		b.admRefresh()
		b.rememberUser(u.Message.From)
		if b.admInviteStart(ctx, u.Message) {
			return
		}
		if !b.allowed(u.Message.From.ID) {
			log.Printf("tg: отклонён user %d", u.Message.From.ID)
			b.admAccessRequest(ctx, u.Message)
			return
		}
		b.admLogKind(u.Message)
		if b.updating() {
			log.Printf("обновление: сообщение не выполнено (идёт обновление)")
			b.updBlockText(ctx, u.Message.Chat.ID)
			return
		}
		if b.admIncoming(ctx, u.Message) {
			return
		}
		b.onText(ctx, u.Message.Chat.ID, u.Message.MessageID, u.Message.Text)
	case u.Callback != nil:
		cb := u.Callback
		b.admRefresh()
		if b.updating() && b.allowed(cb.From.ID) {
			log.Printf("обновление: кнопка не выполнена (идёт обновление)")
			b.answer(ctx, cb.ID, updatingText) // всплывающая подсказка, новых сообщений нет
			return
		}
		b.answer(ctx, cb.ID, "") // всегда отвечаем, иначе у пользователя крутится «часики»
		if !b.allowed(cb.From.ID) || cb.Message == nil {
			return
		}
		log.Printf("кнопка: %s", callbackName(cb.Data))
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

// mainMenu: msg=0 — новое «живое» меню (старое удаляется), иначе редактируем экран.
func (b *Bot) mainMenu(ctx context.Context, chat, msg int64) {
	if msg <= 0 {
		b.liveMenu(ctx, chat, "")
		return
	}
	t, rows := b.menuScreen("")
	b.show(ctx, chat, msg, t, rows)
}

func (b *Bot) statusText(ctx context.Context) string {
	if b.Status != nil {
		return b.Status(ctx)
	}
	return "rtk работает"
}

func (b *Bot) sendStatus(ctx context.Context, chat, msg int64) {
	rows := [][]button{{{"🔄 Обновить", "status:"}}, menuBack(menu.SysMon)}
	if b.Hooks.StatusCard != nil {
		b.async(ctx, chat, msg, "⏳ Собираю данные…", func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
			return b.Hooks.StatusCard(c), rows, true, nil
		})
		return
	}
	b.show(ctx, chat, msg, b.statusText(ctx), rows)
}

func helpText() string {
	var sb strings.Builder
	sb.WriteString("Команды:\n/start, /menu — главное меню\n/status — статус\n\nВсе остальные действия — кнопками в меню.\nДля опытных (можно вводить текстом):\n")
	for _, m := range core.Modules() {
		for _, c := range m.Commands() {
			if c.TG {
				fmt.Fprintf(&sb, "/%s_%s — %s\n", m.Name(), c.Name, c.Title())
			}
		}
	}
	return sb.String()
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
		btn := button{lbl, "a:" + tok + ":" + strconv.Itoa(i)}
		if o.Half && i > 0 && opts[i-1].Half && len(rows) > 0 && len(rows[len(rows)-1]) == 1 {
			rows[len(rows)-1] = append(rows[len(rows)-1], btn) // вторая половина ряда
		} else {
			rows = append(rows, []button{btn})
		}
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
	id, err := u.ask(ctx, prompt, []core.Choice{{ID: "yes", Label: "Да, выполнить", Danger: true}})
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

// progressFn — Env.Progress для команды: заменяет текст её сообщения (то же сообщение, без новых).
// Вызовы сериализуются, а повторы одного и того же текста не уходят в Telegram.
func (b *Bot) progressFn(ctx context.Context, chat int64, u *tgUI) func(string) {
	var mu sync.Mutex
	last := ""
	return func(text string) {
		mu.Lock()
		defer mu.Unlock()
		if text == last {
			return
		}
		last = text
		if id := b.show(ctx, chat, u.msg, text, nil); id > 0 {
			u.msg = id
		}
	}
}

// tgScreen — core.Screen: сообщение бота, которое обновляется вместе с кнопками.
type tgScreen struct {
	b    *Bot
	chat int64
	ui   *tgUI
	// route — экран живой сессии (access_<app>): обновления идут через ShowRoute — правят окно, только пока
	// этот экран в нём открыт, и никогда не затирают другой экран и не шлют новых сообщений.
	route string
}

// Bind привязывает экран к адресу route (вызывать, когда команда превращается в живую сессию).
func (s *tgScreen) Bind(route string) {
	s.b.mu.Lock()
	s.route = route
	msg := s.ui.msg
	s.b.mu.Unlock()
	if msg > 0 && msg == s.b.panelOf(s.chat) {
		s.b.setRoute(s.chat, route)
	}
}

func (s *tgScreen) Update(text string, buttons [][][2]string) { s.update(text, buttons, false) }

// UpdateHTML — как Update, но текст в HTML (parse_mode=HTML; значения должны быть экранированы).
// Если Telegram не принял разметку — уходит тот же текст без тегов.
func (s *tgScreen) UpdateHTML(text string, buttons [][][2]string) { s.update(text, buttons, true) }

func (s *tgScreen) update(text string, buttons [][][2]string, asHTML bool) {
	rows := toRows(buttons)
	s.b.mu.Lock()
	msg, route := s.ui.msg, s.route
	s.b.mu.Unlock()
	if route != "" {
		s.b.ShowRoute(context.Background(), s.chat, route, text, asHTML, buttons)
		if p := s.b.panelOf(s.chat); p > 0 {
			s.b.mu.Lock()
			s.ui.msg = p
			s.b.mu.Unlock()
		}
		return
	}
	if id := s.b.showMode(context.Background(), s.chat, msg, text, rows, asHTML); id > 0 {
		s.b.mu.Lock()
		s.ui.msg = id
		s.b.mu.Unlock()
	}
}

// toRows — ряды {подпись, callback} → кнопки. callback "url:<адрес>" — кнопка-ссылка.
func toRows(buttons [][][2]string) [][]button {
	var rows [][]button
	for _, r := range buttons {
		var row []button
		for _, x := range r {
			if t, ok := strings.CutPrefix(x[1], "copy:"); ok && CopyTextSafe(t) == "" {
				continue // длиннее 256 символов — Telegram отклонит всё сообщение (COPY_TEXT_TOO_LONG)
			}
			row = append(row, button{x[0], x[1]})
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows
}

func (s *tgScreen) Ref() (int64, int64) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return s.chat, s.ui.msg
}

// EditDetached — фоновая правка сообщения бота (сообщение сессии доступа, доступ к приложению): НЕ делает его
// «живым» меню и не шлёт копию при ошибке. Если сообщения больше нет (удалено, слишком старое для правки) и
// resend=true — отправляет одно новое и возвращает его id (вызывающий обязан запомнить id). Иначе возвращает msg.
func (b *Bot) EditDetached(chat, msg int64, text string, buttons [][][2]string, resend bool) int64 {
	return b.editDetached(chat, msg, text, buttons, resend, false)
}

// EditDetachedHTML — как EditDetached, но текст в HTML (parse_mode=HTML; при ошибке разметки — без тегов).
func (b *Bot) EditDetachedHTML(chat, msg int64, text string, buttons [][][2]string, resend bool) int64 {
	return b.editDetached(chat, msg, text, buttons, resend, true)
}

func (b *Bot) editDetached(chat, msg int64, text string, buttons [][][2]string, resend, asHTML bool) int64 {
	b.markDetached(chat, msg)
	rows := toRows(buttons)
	ctx := context.Background()
	if msg > 0 {
		v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
			"text": {prepText(text)}, "reply_markup": {markup(rows)}}
		if asHTML {
			v.Set("parse_mode", "HTML")
			v.Set("link_preview_options", `{"is_disabled":true}`) // ссылки в тексте — без карточки предпросмотра
		}
		err := b.api(ctx, "editMessageText", v, nil)
		if err != nil && asHTML && isParseErr(err) {
			v.Del("parse_mode")
			v.Set("text", prepText(stripTags(text)))
			err = b.api(ctx, "editMessageText", v, nil)
		}
		if err == nil || strings.Contains(err.Error(), "not modified") {
			return msg
		}
		log.Printf("tg editMessageText (фон): %v", err)
		gone := editGone(err)
		if !gone || !resend {
			return msg
		}
	}
	if !resend {
		return msg
	}
	if id := b.sendNewMode(ctx, chat, text, rows, asHTML); id > 0 {
		b.markDetached(chat, id)
		return id
	}
	return msg
}

// EditMessage меняет текст и кнопки сообщения бота по его id (для фоновых обновлений и восстановления после перезапуска).
func (b *Bot) EditMessage(chat, msg int64, text string, buttons [][][2]string) {
	var rows [][]button
	for _, r := range buttons {
		var row []button
		for _, x := range r {
			row = append(row, button{x[0], x[1]})
		}
		rows = append(rows, row)
	}
	b.show(context.Background(), chat, msg, text, rows)
}

// callbackName — имя кнопки для журнала: первые два сегмента callback_data (раздел и шаг), без аргументов,
// где могут быть имена и прочие данные.
func callbackName(data string) string {
	parts := strings.Split(data, ":")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	n := strings.Join(parts, ":")
	if len(n) > 40 {
		n = n[:40]
	}
	return n
}
