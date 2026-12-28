package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/textx"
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
	await    string // ждём текст: rename | arg:<команда> | pkgi | pkgr | clreg|clname|clrate|clip:<mac> | wpw:<n>
	html     bool   // текущий результат — HTML
	extra    [][]button
	kbGone   bool     // старая reply-клавиатура уже убрана в этом запуске
	admCand  *admCand // выбранный, но ещё без срока администратор
	admKB    bool     // показана reply-клавиатура «Выбрать из контактов»
	admKBMsg int64    // сообщение-подсказка с этой клавиатурой
	greetMsg []int64  // уведомления администратору (доступ выдан/истёк) с кнопкой «Меню»

	olds   []int64           // прежние меню, ещё не удалённые (пишутся в файл состояния только при изменении)
	route  string            // открытый в окне экран: menu, m:<раздел>, debug, access_<app>…
	cur    view              // его содержимое (без баннера) — для перерисовки на месте
	hasCur bool              //
	notes  map[string]notice // непрочитанные новости по теме (баннер, счётчик)
	feed   []notice          // история новостей (новые сверху, тема — одна запись), только в памяти
	views  map[string]view   // свежие экраны живых сессий (для перехода по ссылке)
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
	return b.sendNewMode(ctx, chat, text, rows, false)
}

func (b *Bot) sendNewMode(ctx context.Context, chat int64, text string, rows [][]button, html bool) int64 {
	text = prepText(text)
	v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text}}
	if html {
		v.Set("parse_mode", "HTML")
		v.Set("link_preview_options", `{"is_disabled":true}`) // ссылки в тексте — без карточки предпросмотра
	}
	if len(rows) > 0 {
		v.Set("reply_markup", markup(rows))
	}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	err := b.api(ctx, "sendMessage", v, &m)
	if err != nil && html && isParseErr(err) {
		v.Del("parse_mode")
		v.Set("text", prepText(stripTags(text)))
		err = b.api(ctx, "sendMessage", v, &m)
	}
	if err != nil {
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

// show показывает экран: редактирует сообщение msg (если msg > 0), иначе шлёт новое.
// Если редактирование невозможно (сообщение удалено/устарело) — шлёт новое.
func (b *Bot) show(ctx context.Context, chat, msg int64, text string, rows [][]button) int64 {
	return b.showMode(ctx, chat, msg, text, rows, false)
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// stripTags превращает HTML-текст в простой (запасной путь, если Telegram не принял разметку).
func stripTags(s string) string { return html.UnescapeString(tagRe.ReplaceAllString(s, "")) }

func isParseErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "parse entities")
}

// showMode — как show; asHTML включает parse_mode=HTML (значения в text должны быть экранированы).
func (b *Bot) showMode(ctx context.Context, chat, msg int64, text string, rows [][]button, asHTML bool) int64 {
	v := view{text, asHTML, rows}
	if msg > 0 && b.detachedMem(chat, msg) {
		return b.showRaw(ctx, chat, msg, text, rows, asHTML, v)
	}
	return b.renderView(ctx, chat, msg, "", v) // окно чата: с баннером новостей сверху
}

// showRaw — правка/отправка готового текста; v — содержимое экрана без баннера (запоминается для окна).
func (b *Bot) showRaw(ctx context.Context, chat, msg int64, text string, rows [][]button, asHTML bool, cv view) int64 {
	text = prepText(text)
	if msg > 0 {
		v := url.Values{
			"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
			"text": {text}, "reply_markup": {markup(rows)},
		}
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
		if err == nil || strings.Contains(err.Error(), "message is not modified") {
			b.setPanel(chat, msg)
			b.setCur(chat, msg, cv)
			return msg
		}
		log.Printf("tg editMessageText: %v", err)
		if !editGone(err) { // сеть/лимит: окно остаётся прежним, следующая правка повторит попытку
			return msg
		}
	}
	id := b.sendNewMode(ctx, chat, text, rows, asHTML)
	if id != 0 {
		b.setPanel(chat, id)
		b.setCur(chat, id, cv)
	}
	return id
}

// setCur запоминает содержимое окна (если msg — окно чата).
func (b *Bot) setCur(chat, msg int64, v view) {
	st := b.state(chat)
	b.mu.Lock()
	if st.panel == msg {
		st.cur, st.hasCur = v, true
	}
	b.mu.Unlock()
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

// Главное меню — блоки как в веб-интерфейсе KeeneticOS (internal/menu). Блок показывается, если в нём
// (или в его подразделах) есть пункты.
func (b *Bot) sectionShown(sec string) bool {
	if menu.Monitor(sec) != "" && b.Hooks.Monitor != nil {
		return true
	}
	if len(sectionItems(sec)) > 0 || b.sectionExtras(sec) > 0 {
		return true
	}
	for _, c := range menu.Children[sec] {
		if b.sectionShown(c) {
			return true
		}
	}
	return false
}

func (b *Bot) menuScreen(hint string) (string, [][]button) {
	var rows [][]button
	var row []button
	for _, sec := range menu.Blocks {
		if !b.sectionShown(sec) {
			continue
		}
		row = append(row, button{sec, "m:" + sec})
		if len(row) == 2 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []button{{"🔔 Уведомления", "nc:"}}) // подпись с числом новых — в renderView
	name := ""
	if b.Env != nil && b.Env.Cfg != nil {
		name = b.Env.Cfg.Str("router.name", "")
	}
	title := "Главное меню"
	if name != "" {
		title = "Главное меню — «" + name + "»"
	}
	if hint != "" {
		title += "\n\n" + hint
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

// sectionExtras — число особых (не из Command) пунктов раздела.
func (b *Bot) sectionExtras(sec string) int {
	n := 0
	for _, r := range b.extraRows(sec) {
		n += len(r)
	}
	return n
}

// preRows — особые пункты в начале раздела (главные экраны блока).
func (b *Bot) preRows(sec string) [][]button {
	var rows [][]button
	h := b.Hooks
	switch sec {
	case menu.SysMon: // без карточек монитора (Hooks.Monitor) раздел — обычный экран со сводкой
		rows = append(rows, []button{{"📟 Сводка о роутере", "status:"}})
	case menu.Home:
		if h.Devices != nil {
			rows = append(rows, []button{{"👥 Списки клиентов", "dv:"}})
		}
		if h.Wifi != nil {
			rows = append(rows, []button{{"📶 Wi-Fi: сети, пароль, QR", "wl:"}})
		}
	}
	return rows
}

// extraRows — пункты раздела, которые открывают мастера бота (вместе с preRows).
func (b *Bot) extraRows(sec string) [][]button {
	rows := b.preRows(sec)
	h := b.Hooks
	switch sec {
	case menu.Domain:
		if h.DDNSList != nil {
			rows = append(rows, []button{{"🌐 DDNS-сервисы", "dd:"}})
		}
	case menu.Remote:
		if r := b.cloudpubRow(); r != nil {
			rows = append(rows, r)
		}
	case menu.Apps:
		if h.PkgCatalog != nil {
			rows = append(rows, []button{{"⭐ Популярные приложения", "w:ka:"}})
		}
		if h.PkgFind != nil {
			rows = append(rows, []button{{"🔎 Найти и установить", "w:pi:"}})
		}
		if h.PkgInstalled != nil {
			rows = append(rows, []button{{"🗑 Удалить пакет", "w:pr:"}})
		}
	case menu.Control:
		if h.Rename != nil {
			rows = append(rows, []button{{"✏️ Имя роутера", "rn:"}})
		}
	case menu.Access:
		rows = append(rows, b.debugRows()...)
		rows = append(rows, []button{{"👑 Администраторы", "w:adm:"}})
	case menu.Entware:
		if h.UpdateCheck != nil && h.UpdateRun != nil {
			rows = append(rows, []button{{"🔄 Обновить rtk", "w:su:"}})
		}
	case menu.Net:
		if h.Ifaces != nil && h.IfaceSet != nil {
			rows = append(rows, []button{{"🔌 Включить интерфейс", "w:iu:"}, {"⛔️ Выключить интерфейс", "w:id:"}})
		}
	}
	return rows
}

func (b *Bot) sectionScreen(sec string) (string, [][]button) {
	rows := b.preRows(sec)
	for _, it := range sectionItems(sec) {
		c := it.Cmd
		rows = append(rows, []button{{ButtonLabel(&c), "c:" + it.Key}})
	}
	rows = append(rows, b.extraRows(sec)[len(b.preRows(sec)):]...)
	for _, c := range menu.Children[sec] {
		if b.sectionShown(c) {
			rows = append(rows, []button{{c + " ›", "m:" + c}})
		}
	}
	if p := menu.Parent(sec); p != "" {
		rows = append(rows, []button{{"◀️ Назад", "m:" + p}, {"⬅️ Меню", "home:"}})
	} else {
		rows = append(rows, []button{{"◀️ Назад", "home:"}})
	}
	title := menu.Breadcrumb(sec)
	return title, rows
}

// ipStatusWait — сколько раздел ждёт строку статуса IP (дальше — без неё, меню не должно тормозить).
var ipStatusWait = 3 * time.Second

// sectionHeader — текст раздела со строками состояния: для «🌍 Доменное имя и доступ» — белый/серый IP и
// краткая сводка DDNS. Обе проверки идут параллельно и ждутся не дольше ipStatusWait. hideDDNS=true —
// DDNS здесь бесполезен (Hooks.DDNSShow): строка сводки не выводится, кнопку «🌐 DDNS-сервисы» надо убрать.
func (b *Bot) sectionHeader(ctx context.Context, sec, title string) (string, bool) {
	if sec != menu.Domain || (b.Hooks.IPStatus == nil && b.Hooks.DDNSList == nil) {
		return title, false
	}
	type ddRes struct {
		line string
		n    int
		ok   bool
	}
	ipc, ddc := make(chan string, 1), make(chan ddRes, 1)
	if b.Hooks.IPStatus != nil {
		go func() {
			defer func() {
				if recover() != nil {
					ipc <- ""
				}
			}()
			ipc <- b.Hooks.IPStatus(ctx)
		}()
	} else {
		ipc <- ""
	}
	if b.Hooks.DDNSList != nil {
		go func() {
			defer func() {
				if recover() != nil {
					ddc <- ddRes{}
				}
			}()
			l, err := b.Hooks.DDNSList(ctx)
			if err != nil {
				ddc <- ddRes{line: "DDNS: не удалось прочитать настройки"}
				return
			}
			ddc <- ddRes{line: ddnsSummary(l), n: len(l), ok: true}
		}()
	} else {
		ddc <- ddRes{}
	}
	timeout := time.After(ipStatusWait)
	var ip string
	var dd ddRes
	gotIP, gotDD, ipLate := false, false, false
	for !(gotIP && gotDD) {
		select {
		case ip = <-ipc:
			gotIP = true
		case dd = <-ddc:
			gotDD = true
		case <-timeout:
			if !gotIP {
				ip, ipLate = "⏳ Тип IP ещё проверяется — откройте раздел снова через несколько секунд.", true
			}
			gotIP, gotDD = true, true
		case <-ctx.Done():
			gotIP, gotDD = true, true
		}
	}
	hide := false
	if dd.ok && !ipLate && b.Hooks.DDNSShow != nil && !b.Hooks.DDNSShow(ctx, dd.n) {
		hide, dd.line = true, ""
	}
	var lines []string
	for _, l := range []string{ip, dd.line} {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return title, hide
	}
	return title + "\n\n" + strings.Join(lines, "\n"), hide
}

// dropRows — ряды без кнопок с данным callback.
func dropRows(rows [][]button, data string) [][]button {
	var out [][]button
	for _, r := range rows {
		var nr []button
		for _, x := range r {
			if x.Data != data {
				nr = append(nr, x)
			}
		}
		if len(nr) > 0 {
			out = append(out, nr)
		}
	}
	return out
}

// ---- страницы ----

func (b *Bot) pageRows(st *chatState) [][]button {
	var nav []button
	last := len(st.pages) - 1
	if st.page > 0 { // как и ◀, кнопки перехода в начало/конец скрыты на краю
		nav = append(nav, button{"⏮", "pg:0"}, button{"◀", "pg:" + strconv.Itoa(st.page-1)})
	}
	nav = append(nav, button{fmt.Sprintf("%d/%d", st.page+1, len(st.pages)), "noop:"})
	if st.page < last {
		nav = append(nav, button{"▶", "pg:" + strconv.Itoa(st.page+1)}, button{"⏭", "pg:" + strconv.Itoa(last)})
	}
	rows := [][]button{nav}
	rows = append(rows, st.extra...)
	back := []button{}
	if st.pageBack != "" {
		back = append(back, button{"◀ Назад", st.pageBack})
	}
	back = append(back, button{"⬅️ Меню", "home:"})
	return append(rows, back)
}

// resOpt — как показать результат команды.
type resOpt struct {
	HTML  bool
	Extra [][]button // доп. кнопки (сырой ответ, «все», подробности)
	End   bool       // открыть с последней страницы (журналы: свежие строки внизу); иначе — с первой
}

func (b *Bot) showResult(ctx context.Context, chat, msg int64, text, back string) {
	b.showResultO(ctx, chat, msg, text, back, resOpt{})
}

// showResultO показывает результат команды: короткий — на экране, длинный — постранично.
func (b *Bot) showResultO(ctx context.Context, chat, msg int64, text, back string, o resOpt) {
	st := b.state(chat)
	pages := textx.Paginate(strings.TrimRight(text, "\n"), pageRunes, pageLines)
	if !o.HTML && textx.HasPath(text) { // пути — в <code>, чтобы Telegram не делал из «/opt» команду
		for i := range pages {
			pages[i] = textx.HTMLPaths(pages[i])
		}
		o.HTML = true
	}
	if len(pages) == 1 {
		rows := append([][]button{}, o.Extra...)
		row := []button{}
		if back != "" {
			row = append(row, button{"◀ Назад", back})
		}
		row = append(row, button{"⬅️ Меню", "home:"})
		rows = append(rows, row)
		b.showMode(ctx, chat, msg, pages[0], rows, o.HTML)
		return
	}
	b.mu.Lock()
	start := 0 // списки (процессы, клиенты, пакеты…) — с первой страницы
	if o.End {
		start = len(pages) - 1 // журнал: сразу последняя страница, где итог
	}
	st.pages, st.page, st.pageBack, st.html, st.extra = pages, start, back, o.HTML, o.Extra
	b.mu.Unlock()
	b.showMode(ctx, chat, msg, pages[start], b.pageRows(st), o.HTML)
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
	asHTML := st.html
	b.mu.Unlock()
	b.showMode(ctx, chat, msg, txt, b.pageRows(st), asHTML)
}
