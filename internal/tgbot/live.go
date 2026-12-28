package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// «Одно живое меню»: у чата ровно одно сообщение-экран. Его id хранится в памяти и в файле
// состояния (переживает перезапуск демона). Текст пользователя и /menu удаляют старое меню и
// присылают одно новое — сообщения-меню не копятся.

const defaultKBNoticeDelay = 3 * time.Second

type stateFile struct {
	Panels map[string]int64   `json:"panels"`
	Olds   map[string][]int64 `json:"olds,omitempty"` // прежние меню, которые не удалось удалить (уберём при старте)
}

func (b *Bot) loadState() {
	if b.StatePath == "" {
		return
	}
	data, err := os.ReadFile(b.StatePath)
	if err != nil {
		return
	}
	var sf stateFile
	if json.Unmarshal(data, &sf) != nil {
		return
	}
	for k, ids := range sf.Olds {
		if chat, err := strconv.ParseInt(k, 10, 64); err == nil {
			st := b.state(chat)
			b.mu.Lock()
			st.olds = append(st.olds, ids...)
			b.mu.Unlock()
		}
	}
	for k, id := range sf.Panels {
		if chat, err := strconv.ParseInt(k, 10, 64); err == nil && id > 0 {
			st := b.state(chat)
			b.mu.Lock()
			if st.panel == 0 {
				st.panel = id
			}
			b.mu.Unlock()
		}
	}
}

func (b *Bot) saveState() {
	if b.StatePath == "" {
		return
	}
	sf := stateFile{Panels: map[string]int64{}, Olds: map[string][]int64{}}
	b.mu.Lock()
	for chat, st := range b.chats {
		if st.panel > 0 {
			sf.Panels[strconv.FormatInt(chat, 10)] = st.panel
		}
		if len(st.olds) > 0 {
			sf.Olds[strconv.FormatInt(chat, 10)] = append([]int64(nil), st.olds...)
		}
	}
	b.mu.Unlock()
	data, _ := json.Marshal(sf)
	tmp := b.StatePath + ".tmp"
	if err := os.MkdirAll(filepath.Dir(b.StatePath), 0o755); err == nil {
		if err := os.WriteFile(tmp, data, 0o600); err == nil {
			if err := os.Rename(tmp, b.StatePath); err != nil {
				log.Printf("tg: файл состояния: %v", err)
			}
		}
	}
}

// markDetached помечает сообщение как отдельное (сообщение сессии отладки, доступа): оно никогда не становится
// «живым» меню, меню его не удаляет, а нажатия чужих кнопок под ним открывают новое сообщение, не правя это.
func (b *Bot) markDetached(chat, msg int64) {
	if msg <= 0 {
		return
	}
	st := b.state(chat)
	b.mu.Lock()
	if b.detached == nil {
		b.detached = map[[2]int64]bool{}
	}
	b.detached[[2]int64{chat, msg}] = true
	if st.panel == msg {
		st.panel = 0
	}
	b.mu.Unlock()
}

func (b *Bot) detachedMem(chat, msg int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.detached[[2]int64{chat, msg}]
}

// isDetached — отдельное ли это сообщение (в памяти или по данным демона: файл сессии, сохранённые доступы).
func (b *Bot) isDetached(chat, msg int64) bool {
	if msg <= 0 {
		return false
	}
	if b.detachedMem(chat, msg) {
		return true
	}
	if b.Hooks.IsDetached != nil && b.Hooks.IsDetached(chat, msg) {
		b.markDetached(chat, msg)
		return true
	}
	return false
}

// setPanel запоминает сообщение-экран чата.
func (b *Bot) setPanel(chat, id int64) {
	if b.detachedMem(chat, id) {
		return
	}
	st := b.state(chat)
	b.mu.Lock()
	changed := st.panel != id
	if changed && st.panel > 0 && id > 0 && !b.detached[[2]int64{chat, st.panel}] && !slices.Contains(st.olds, st.panel) && len(st.olds) < 20 {
		st.olds = append(st.olds, st.panel) // прежнее меню: удалим (сразу или при старте), чтобы в чате было одно
	}
	st.panel = id
	b.mu.Unlock()
	if changed && id > 0 {
		b.saveState()
	}
}

func (b *Bot) panelOf(chat int64) int64 {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return st.panel
}

// deleteMsg удаляет сообщение; любые ошибки (старше 48 ч, уже удалено, нет прав) игнорируются.
func (b *Bot) deleteMsg(ctx context.Context, chat, id int64) {
	if id <= 0 {
		return
	}
	_ = b.api(ctx, "deleteMessage", url.Values{
		"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(id, 10)},
	}, nil)
	b.forgetOld(chat, id)
}

// forgetOld убирает id из прежних меню (файл пишется, только если список изменился).
func (b *Bot) forgetOld(chat, id int64) {
	st := b.state(chat)
	b.mu.Lock()
	i := slices.Index(st.olds, id)
	if i >= 0 {
		st.olds = slices.Delete(st.olds, i, i+1)
	}
	b.mu.Unlock()
	if i >= 0 {
		b.saveState()
	}
}

// cleanupOld удаляет все запомненные прежние меню чата (ошибки — старше 48 ч, уже удалено — не важны).
// all=true — и текущее окно (перед новым меню по /start).
func (b *Bot) cleanupOld(ctx context.Context, chat int64, all bool) {
	st := b.state(chat)
	b.mu.Lock()
	ids := append([]int64(nil), st.olds...)
	st.olds = nil
	p := st.panel
	if all && p > 0 && !b.detached[[2]int64{chat, p}] {
		ids = append(ids, p)
		st.panel, st.hasCur = 0, false
	}
	b.mu.Unlock()
	for _, id := range ids {
		_ = b.api(ctx, "deleteMessage", url.Values{
			"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(id, 10)}}, nil)
	}
	if len(ids) > 0 {
		b.saveState()
	}
}

// cleanupAllOld — при старте демона: в каждом чате остаётся не больше одного меню (последнее — окно).
func (b *Bot) cleanupAllOld(ctx context.Context) {
	b.mu.Lock()
	var chats []int64
	for c, st := range b.chats {
		if len(st.olds) > 0 {
			chats = append(chats, c)
		}
	}
	b.mu.Unlock()
	for _, c := range chats {
		b.cleanupOld(ctx, c, false)
	}
}

// liveMenu присылает ОДНО новое главное меню и удаляет прежнее. hint — подсказка внутри меню.
func (b *Bot) liveMenu(ctx context.Context, chat int64, hint string, keep ...int64) {
	old := b.panelOf(chat)
	t, rows := b.menuScreen(hint)
	id := b.renderView(ctx, chat, 0, "menu", view{t, false, rows})
	if id == 0 {
		return
	}
	if old > 0 && id > 0 && old != id && !(len(keep) > 0 && keep[0] == old) && !b.isDetached(chat, old) {
		b.deleteMsg(ctx, chat, old)
	}
}

// adoptPanel: нажатие пришло с сообщения msg. Если это не запомненное меню, старое удаляем:
// рабочим становится то, с которым работает пользователь.
func (b *Bot) adoptPanel(ctx context.Context, chat, msg int64) {
	old := b.panelOf(chat)
	if msg <= 0 || old == msg || b.isDetached(chat, msg) {
		return
	}
	b.setPanel(chat, msg)
	if old > 0 && !b.isDetached(chat, old) {
		b.deleteMsg(ctx, chat, old)
	}
}

// removeKeyboard убирает «залипшую» reply-клавиатуру прежнего бота на этом токене.
// remove_keyboard можно отправить только отдельным сообщением (одно reply_markup на сообщение),
// поэтому шлём короткое служебное и удаляем его через пару секунд.
func (b *Bot) removeKeyboard(ctx context.Context, chat int64) {
	st := b.state(chat)
	b.mu.Lock()
	st.kbGone = true
	b.mu.Unlock()
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	err := b.api(ctx, "sendMessage", url.Values{
		"chat_id": {strconv.FormatInt(chat, 10)}, "text": {"🔄 Обновляю панель управления…"},
		"reply_markup": {`{"remove_keyboard":true}`},
	}, &m)
	if err != nil {
		log.Printf("tg remove_keyboard: %v", err)
		return
	}
	if m.MessageID <= 0 {
		return
	}
	d := b.KBNoticeDelay
	if d == 0 {
		d = defaultKBNoticeDelay
	}
	if d < 0 {
		b.deleteMsg(ctx, chat, m.MessageID)
		return
	}
	time.AfterFunc(d, func() { defer safe.Recover("tgbot/live"); b.deleteMsg(context.Background(), chat, m.MessageID) })
}

func (b *Bot) kbRemoved(chat int64) bool {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return st.kbGone
}

// initTelegram: один раз после выбора маршрута. Снимаем webhook (он блокирует getUpdates, ошибка 409),
// задаём команды и кнопку меню. Любые ошибки некритичны.
func (b *Bot) initTelegram(ctx context.Context) {
	b.cleanupAllOld(ctx)
	var wh struct {
		URL string `json:"url"`
	}
	if err := b.api(ctx, "getWebhookInfo", url.Values{}, &wh); err == nil && wh.URL != "" {
		log.Printf("tg: найден webhook, снимаю (он мешает getUpdates)")
		if err := b.api(ctx, "deleteWebhook", url.Values{}, nil); err != nil {
			log.Printf("tg deleteWebhook: %v", err)
		}
	}
	// /start в список не включаем: он делает то же, что /menu (обработчик /start остаётся).
	cmds, _ := json.Marshal([]map[string]string{
		{"command": "menu", "description": "Показать меню"},
	})
	if err := b.api(ctx, "setMyCommands", url.Values{"commands": {string(cmds)}}, nil); err != nil {
		log.Printf("tg setMyCommands: %v", err)
	}
	if err := b.api(ctx, "setChatMenuButton", url.Values{"menu_button": {`{"type":"commands"}`}}, nil); err != nil {
		log.Printf("tg setChatMenuButton: %v", err)
	}
}

// Notify отправляет уведомление всем разрешённым пользователям (отдельным сообщением с кнопкой меню).
// Возвращает ошибку, если не удалось доставить никому (нет связи с Telegram) — вызывающий повторит позже.
func (b *Bot) Notify(ctx context.Context, text string) error {
	if b.httpc() == nil {
		return errors.New("нет связи с Telegram")
	}
	var last error
	okAny := false
	for _, id := range b.allowedIDs() {
		v := url.Values{"chat_id": {strconv.FormatInt(id, 10)}, "text": {prepText(text)}, "parse_mode": {"HTML"},
			"reply_markup": {markup([][]button{{{"🏠 Меню", "nm:"}}})}}
		if err := b.api(ctx, "sendMessage", v, nil); err != nil {
			last = err
			continue
		}
		okAny = true
	}
	if !okAny && last != nil {
		return last
	}
	return nil
}

// NotifyMenu — как Notify, но с кнопкой «🏠 Меню» (nm: открывает меню новым сообщением). Возвращает ошибку, если не доставлено никому.
func (b *Bot) NotifyMenu(ctx context.Context, text string) error { return b.Notify(ctx, text) }

// EditOrSend правит сообщение chat/msg (HTML) и ставит кнопки buttons; если правка не удалась — отправляет новое
// сообщение в тот же чат. true — сообщение доставлено (правкой или новым).
func (b *Bot) EditOrSend(ctx context.Context, chat, msg int64, text string, buttons [][][2]string) bool {
	var rows [][]button
	for _, r := range buttons {
		var row []button
		for _, x := range r {
			row = append(row, button{x[0], x[1]})
		}
		rows = append(rows, row)
	}
	if msg > 0 {
		v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
			"text": {prepText(text)}, "parse_mode": {"HTML"}, "reply_markup": {markup(rows)}}
		err := b.api(ctx, "editMessageText", v, nil)
		if err == nil || strings.Contains(err.Error(), "not modified") {
			return true
		}
		log.Printf("tg editMessageText (итог обновления): %v", err)
		if !editGone(err) {
			return false
		}
	}
	return b.sendNewMode(ctx, chat, text, rows, true) != 0
}

// NotifyClient — уведомление о новом клиенте с кнопками управления (владельцу: зарегистрировать, политика,
// диапазон Wi-Fi, заблокировать; остальным — только карточка). Нажатие открывает НОВОЕ сообщение, а это остаётся как есть.
func (b *Bot) NotifyClient(ctx context.Context, text, mac string) error {
	if b.httpc() == nil {
		return errors.New("нет связи с Telegram")
	}
	var last error
	okAny := false
	for _, id := range b.allowedIDs() {
		rows := [][]button{{{"👤 Карточка клиента", "cl:c:" + mac}}}
		if b.isOwner(id) {
			rows = [][]button{
				{{"✅ Зарегистрировать", "cl:rg:" + mac}, {"🛡 Политика доступа", "cl:po:" + mac}},
				{{"📶 Диапазон Wi-Fi", "cl:bd:" + mac}, {"⛔️ Заблокировать", "cl:bk:" + mac}},
				{{"👤 Карточка клиента", "cl:c:" + mac}},
			}
		}
		rows = append(rows, []button{{"🏠 Меню", "nm:"}})
		v := url.Values{"chat_id": {strconv.FormatInt(id, 10)}, "text": {prepText(text)}, "parse_mode": {"HTML"},
			"reply_markup": {markup(rows)}}
		var m struct {
			MessageID int64 `json:"message_id"`
		}
		if err := b.api(ctx, "sendMessage", v, &m); err != nil {
			last = err
			continue
		}
		b.markDetached(id, m.MessageID)
		okAny = true
	}
	if !okAny && last != nil {
		return last
	}
	return nil
}

// NotifyMsgs — как Notify, но возвращает id отправленных сообщений (чат → сообщение), чтобы потом их править.
func (b *Bot) NotifyMsgs(ctx context.Context, text string) (map[int64]int64, error) {
	if b.httpc() == nil {
		return nil, errors.New("нет связи с Telegram")
	}
	ids := map[int64]int64{}
	var last error
	for _, id := range b.allowedIDs() {
		v := url.Values{"chat_id": {strconv.FormatInt(id, 10)}, "text": {prepText(text)}, "parse_mode": {"HTML"},
			"reply_markup": {markup([][]button{{{"🏠 Меню", "nm:"}}})}}
		var m struct {
			MessageID int64 `json:"message_id"`
		}
		if err := b.api(ctx, "sendMessage", v, &m); err != nil {
			last = err
			continue
		}
		ids[id] = m.MessageID
	}
	if len(ids) == 0 && last != nil {
		return nil, last
	}
	return ids, nil
}

// NotifyEdit — изменить текст уведомлений, отправленных NotifyMsgs.
func (b *Bot) NotifyEdit(ctx context.Context, ids map[int64]int64, text string) error {
	var last error
	for chat, msg := range ids {
		if msg <= 0 {
			continue
		}
		v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
			"text": {prepText(text)}, "parse_mode": {"HTML"}, "reply_markup": {markup([][]button{{{"🏠 Меню", "nm:"}}})}}
		if err := b.api(ctx, "editMessageText", v, nil); err != nil && !strings.Contains(err.Error(), "not modified") {
			last = err
		}
	}
	return last
}

// ---- входящий текст ----

func isCommandText(t string) bool { return strings.HasPrefix(strings.TrimSpace(t), "/") }

func (b *Bot) onText(ctx context.Context, chat, msgID int64, text string) {
	st := b.state(chat)
	b.mu.Lock()
	await := st.await
	b.mu.Unlock()
	trim := strings.TrimSpace(text)

	if await != "" && !isCommandText(trim) {
		b.mu.Lock()
		st.await = ""
		b.mu.Unlock()
		b.onAwaited(ctx, chat, msgID, await, text)
		return
	}
	if isCommandText(trim) {
		b.mu.Lock()
		st.await = ""
		b.mu.Unlock()
	}
	f := strings.Fields(text)
	name := ""
	if len(f) > 0 && strings.HasPrefix(f[0], "/") {
		name = strings.TrimPrefix(strings.SplitN(f[0], "@", 2)[0], "/")
	}
	// старая клавиатура: на /start всегда, на любое другое первое сообщение после запуска демона — один раз
	deep := name == "start" && len(f) > 1
	if !deep && (name == "start" || !b.kbRemoved(chat)) { // ссылка из баннера (/start <параметр>) — без служебных сообщений
		b.removeKeyboard(ctx, chat)
	}
	switch name {
	case "":
		// произвольный текст: удаляем его и подсказываем прямо в меню (отдельного сообщения нет)
		b.deleteMsg(ctx, chat, msgID)
		hint := "ℹ️ Я понимаю кнопки. Выберите раздел ниже."
		b.setRoute(chat, "menu")
		if p := b.panelOf(chat); p > 0 {
			t, rows := b.menuScreen(hint)
			b.show(ctx, chat, p, t, rows)
			return
		}
		b.liveMenu(ctx, chat, hint)
		return
	case "start", "menu":
		b.deleteMsg(ctx, chat, msgID)
		b.greetDrop(ctx, chat)
		if name == "start" && len(f) > 1 { // ссылка из баннера: то же окно, без нового сообщения
			b.onStartParam(ctx, chat, f[1])
			return
		}
		b.cleanupOld(ctx, chat, true) // все прежние меню — долой: в чате останется одно свежее
		b.liveMenu(ctx, chat, "")
		return
	case "status":
		b.deleteMsg(ctx, chat, msgID)
		b.sendStatus(ctx, chat, b.panelOf(chat))
		return
	case "help":
		b.deleteMsg(ctx, chat, msgID)
		b.showResult(ctx, chat, b.panelOf(chat), helpText(), "")
		return
	}
	b.deleteMsg(ctx, chat, msgID)
	b.setRoute(chat, "cmd:"+name)
	b.runCommand(ctx, chat, b.panelOf(chat), name, f[1:])
}
