package tgbot

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/textx"
)

// Навигация: переходы по меню редактируют ТО ЖЕ сообщение (editMessageText), новое сообщение —
// только для /start, /menu и длинных результатов. Длинные ответы показываются постранично (◀ ▶).

const (
	pageRunes = 3500 // запас до лимита Telegram 4096
	pageLines = 45
	labelMax  = 24
)

type chatState struct {
	panel    int64    // сообщение-«экран», которое редактируем
	section  string   // текущий раздел (для «◀ Назад»)
	pages    []string // страницы последнего длинного ответа
	page     int
	pageBack string // callback «назад» со страницы
	await    string // ждём текст: "rename"
}

func (b *Bot) state(chat int64) *chatState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chats == nil {
		b.chats = map[int64]*chatState{}
	}
	st := b.chats[chat]
	if st == nil {
		st = &chatState{}
		b.chats[chat] = st
	}
	return st
}

func markup(rows [][]button) string {
	if len(rows) == 0 {
		return `{"inline_keyboard":[]}`
	}
	kb, _ := json.Marshal(map[string]any{"inline_keyboard": rows})
	return string(kb)
}

// sendNew отправляет новое сообщение и возвращает его id.
// noID — sendMessage прошёл, но id в ответе нет (так отвечают некоторые моки).
const noID = -1

func (b *Bot) sendNew(ctx context.Context, chat int64, text string, rows [][]button) int64 {
	text = prepText(text)
	v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text}}
	if len(rows) > 0 {
		v.Set("reply_markup", markup(rows))
	}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.api(ctx, "sendMessage", v, &m); err != nil {
		log.Printf("tg sendMessage: %v", err)
		return 0
	}
	if m.MessageID == 0 {
		return noID
	}
	return m.MessageID
}

// prepText: непустой текст, валидный UTF-8, не длиннее лимита Telegram.
func prepText(text string) string {
	text = textx.ValidUTF8(text)
	if strings.TrimSpace(text) == "" {
		return "OK"
	}
	if textx.Runes(text) > 4096 {
		text = textx.TruncRunes(text, 4096)
	}
	return text
}

// show показывает экран: редактирует сообщение msg (если msg != 0), иначе шлёт новое.
// Если редактирование невозможно (сообщение удалено/устарело) — шлёт новое.
func (b *Bot) show(ctx context.Context, chat, msg int64, text string, rows [][]button) int64 {
	text = prepText(text)
	if msg > 0 {
		v := url.Values{
			"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
			"text": {text}, "reply_markup": {markup(rows)},
		}
		err := b.api(ctx, "editMessageText", v, nil)
		if err == nil || strings.Contains(err.Error(), "message is not modified") {
			b.state(chat).panel = msg
			return msg
		}
		log.Printf("tg editMessageText: %v", err)
	}
	id := b.sendNew(ctx, chat, text, rows)
	if id != 0 {
		b.state(chat).panel = id
	}
	return id
}

func (b *Bot) answer(ctx context.Context, id, text string) {
	v := url.Values{"callback_query_id": {id}}
	if text != "" {
		v.Set("text", text)
	}
	if err := b.api(ctx, "answerCallbackQuery", v, nil); err != nil {
		log.Printf("tg answerCallbackQuery: %v", err)
	}
}

// ---- подписи кнопок ----

// ButtonLabel — короткая человеческая подпись: Label, иначе Help без пометок [cli-doc] и синтаксиса;
// обрезка только по рунам, ≤ labelMax рун (с «⚠️ » для опасных).
func ButtonLabel(c *core.Command) string {
	l := c.Label
	if l == "" {
		l = c.Help
		if i := strings.Index(l, " ["); i > 0 {
			l = l[:i]
		}
	}
	l = strings.TrimSpace(textx.ValidUTF8(l))
	prefix := ""
	if c.Admin {
		prefix = "⚠️ "
	}
	return prefix + textx.TruncRunes(l, labelMax)
}

var menuOrder = []string{
	"📊 Система", "🌐 Интернет", "👥 Клиенты", "📶 Wi-Fi", "🔀 Правила", "💾 Накопители",
	"⬆️ Обновления", "📜 Журнал", "📦 Пакеты", "🔓 Удалённый доступ", "🛡 Обход/WARP", "🧭 Диагностика",
}

func orderedMenus() []string {
	m := menus()
	var out []string
	seen := map[string]bool{}
	for _, n := range menuOrder {
		if _, ok := m[n]; ok {
			out = append(out, n)
			seen[n] = true
		}
	}
	var rest []string
	for n := range m {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	// стабильный порядок для неизвестных разделов
	for i := 0; i < len(rest); i++ {
		for j := i + 1; j < len(rest); j++ {
			if rest[j] < rest[i] {
				rest[i], rest[j] = rest[j], rest[i]
			}
		}
	}
	return append(out, rest...)
}

func (b *Bot) menuScreen() (string, [][]button) {
	names := orderedMenus()
	var rows [][]button
	for i := 0; i < len(names); i += 2 {
		row := []button{{names[i], "m:" + names[i]}}
		if i+1 < len(names) {
			row = append(row, button{names[i+1], "m:" + names[i+1]})
		}
		rows = append(rows, row)
	}
	rows = append(rows, []button{{"📟 Статус", "status:"}})
	name := ""
	if b.Env != nil && b.Env.Cfg != nil {
		name = b.Env.Cfg.Str("router.name", "")
	}
	title := "Главное меню"
	if name != "" {
		title = "Главное меню — «" + name + "»"
	}
	return title, rows
}

// sectionItems — пары (модуль_команда, команда) раздела.
func sectionItems(sec string) []struct {
	Key string
	Cmd core.Command
} {
	var out []struct {
		Key string
		Cmd core.Command
	}
	for _, key := range menus()[sec] {
		mod, name, _ := strings.Cut(key, "_")
		c, err := core.Find(mod, name)
		if err == nil {
			out = append(out, struct {
				Key string
				Cmd core.Command
			}{key, *c})
		}
	}
	return out
}

func (b *Bot) sectionScreen(sec string) (string, [][]button) {
	var rows [][]button
	for _, it := range sectionItems(sec) {
		c := it.Cmd
		rows = append(rows, []button{{ButtonLabel(&c), "c:" + it.Key}})
	}
	if sec == "📊 Система" && b.Hooks.Rename != nil {
		rows = append(rows, []button{{"✏️ Имя роутера", "rn:"}})
	}
	rows = append(rows, []button{{"⬅️ Меню", "home:"}})
	return sec, rows
}

// ---- страницы ----

func (b *Bot) pageRows(st *chatState) [][]button {
	var nav []button
	if st.page > 0 {
		nav = append(nav, button{"◀", "pg:" + strconv.Itoa(st.page-1)})
	}
	nav = append(nav, button{fmt.Sprintf("%d/%d", st.page+1, len(st.pages)), "noop:"})
	if st.page < len(st.pages)-1 {
		nav = append(nav, button{"▶", "pg:" + strconv.Itoa(st.page+1)})
	}
	rows := [][]button{nav}
	back := []button{}
	if st.pageBack != "" {
		back = append(back, button{"◀ Назад", st.pageBack})
	}
	back = append(back, button{"⬅️ Меню", "home:"})
	return append(rows, back)
}

// showResult показывает результат команды: короткий — на экране, длинный — постранично.
func (b *Bot) showResult(ctx context.Context, chat, msg int64, text, back string) {
	st := b.state(chat)
	pages := textx.Paginate(strings.TrimRight(text, "\n"), pageRunes, pageLines)
	if len(pages) == 1 {
		rows := [][]button{}
		row := []button{}
		if back != "" {
			row = append(row, button{"◀ Назад", back})
		}
		row = append(row, button{"⬅️ Меню", "home:"})
		rows = append(rows, row)
		b.show(ctx, chat, msg, pages[0], rows)
		return
	}
	b.mu.Lock()
	st.pages, st.page, st.pageBack = pages, 0, back
	b.mu.Unlock()
	b.show(ctx, chat, msg, pages[0], b.pageRows(st))
}

func (b *Bot) showPage(ctx context.Context, chat, msg int64, n int) {
	st := b.state(chat)
	b.mu.Lock()
	if n < 0 || n >= len(st.pages) {
		b.mu.Unlock()
		return
	}
	st.page = n
	txt := st.pages[n]
	b.mu.Unlock()
	b.show(ctx, chat, msg, txt, b.pageRows(st))
}
