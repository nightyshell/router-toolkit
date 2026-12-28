package tgbot

import (
	"context"
	"fmt"
	"html"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// «Одно окно»: у чата одно сообщение-меню (panel). Бот помнит, какой экран в нём открыт (route) и его
// содержимое, чтобы в любой момент перерисовать его на месте. Фоновые новости (смена адресов туннелей и т.п.)
// НЕ шлются новыми сообщениями: они копятся в хранилище чата по ключу темы (повтор той же темы перезаписывает
// запись) и показываются свёрнутой цитатой <blockquote expandable> над текущим экраном. Если пользователь уже
// смотрит экран, к которому относится новость, — баннера нет, экран просто обновляется.
//
// Переходы из баннера — ссылки https://t.me/<бот>?start=<параметр>: Telegram присылает «/start <параметр>»,
// бот удаляет это сообщение и перерисовывает то же окно (notif_clear — убрать новости, go_<экран> — перейти).

type notice struct {
	key   string
	route string // экран, к которому относится новость ("" — ни к какому)
	html  string // текст новости (HTML, значения экранированы)
	at    time.Time
}

// view — содержимое экрана.
type view struct {
	text   string
	asHTML bool
	rows   [][]button
}

const (
	clearParam   = "notif_clear"
	bannerBudget = 1500 // рун на баннер (лимит сообщения — 4096)
)

var startParamRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// routeParam — параметр /start для перехода на экран route ("" — экран не адресуется ссылкой).
func routeParam(route string) string {
	if route == "" {
		return ""
	}
	p := "go_" + route
	if !startParamRe.MatchString(p) {
		return ""
	}
	return p
}

// covers — экран route показывает то, о чём новость с адресом nr (раздел «Удалённый доступ» — все доступы).
func covers(route, nr string) bool {
	return route != "" && (nr == route || route == remoteRoute && strings.HasPrefix(nr, "access_"))
}

// routeOf — экран, который открывает нажатие с данными data.
func routeOf(data string) string {
	kind, rest, _ := strings.Cut(data, ":")
	switch {
	case kind == "nm" || kind == "home" || data == "":
		return "menu"
	case kind == "nc":
		return "nc"
	case kind == "m" && rest == menu.Remote, kind == "rk" || kind == "rx" || kind == "rr":
		return remoteRoute
	case kind == "m" && rest == menu.Storage, kind == "sv" && rest == "":
		return "m:" + menu.Storage
	case kind == "sv":
		return "sv:" + rest
	case kind == "sa":
		return "sa:"
	case kind == "m":
		return "m:" + rest
	case kind == "w" && strings.HasPrefix(rest, "xg"), kind == "dr" || kind == "dx" || kind == "dc":
		return "debug"
	case kind == "ar" || kind == "ac":
		return "access_" + rest
	}
	return kind + ":"
}

// username — имя бота для ссылок t.me (getMe один раз; в офлайне — пусто, ссылки не ставятся).
func (b *Bot) username(ctx context.Context) string {
	b.mu.Lock()
	if b.Username != "" || b.meTried {
		u := b.Username
		b.mu.Unlock()
		return u
	}
	b.meTried = true
	b.mu.Unlock()
	var me struct {
		Username string `json:"username"`
	}
	if err := b.api(ctx, "getMe", nil, &me); err == nil && me.Username != "" {
		b.mu.Lock()
		b.Username = me.Username
		b.mu.Unlock()
		return me.Username
	}
	return ""
}

func startLink(user, param, label string) string {
	if user == "" || param == "" {
		return ""
	}
	return `<a href="` + html.EscapeString("https://t.me/"+user+"?start="+param) + `">` + label + `</a>`
}

// banner — свёрнутая цитата с новостями (пусто, если новостей нет).
func banner(user string, notes []notice, budget int) string {
	if len(notes) == 0 {
		return ""
	}
	var parts []string
	for _, n := range notes {
		t := n.html
		if textx.Runes(t) > budget/len(notes) { // длинную новость — одной строкой без разметки
			first, _, _ := strings.Cut(stripTags(t), "\n")
			t = html.EscapeString(textx.TruncRunes(first, budget/len(notes)))
		}
		if !n.at.IsZero() {
			t = n.at.In(time.Local).Format("15:04") + " " + t
		}
		if l := startLink(user, routeParam(n.route), "↗️"); l != "" {
			t = l + " " + t
		}
		parts = append(parts, t)
	}
	s := "<blockquote expandable>" + strings.Join(parts, "\n\n")
	if l := startLink(user, clearParam, "✕ Скрыть"); l != "" {
		s += "\n" + l // отдельной строкой: не путать с последней ссылкой
	}
	return s + "</blockquote>\n"
}

// compose — экран с баннером сверху. Простой текст экранируется, итог — всегда HTML.
func compose(user string, notes []notice, v view) (string, bool) {
	if len(notes) == 0 {
		return v.text, v.asHTML
	}
	body := v.text
	if !v.asHTML {
		body = html.EscapeString(body)
	}
	budget := bannerBudget
	if r := 4000 - textx.Runes(body); r < budget {
		budget = r
	}
	if budget < 200 {
		return v.text, v.asHTML // экран сам на весь лимит — без баннера, он появится на следующем
	}
	return banner(user, notes, budget) + body, true
}

// notesOf — новости чата по времени (под b.mu).
func (st *chatState) notesSorted() []notice {
	var out []notice
	for _, n := range st.notes {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

// renderView рисует v в окне msg с баннером (route — открытый экран; новости этого экрана снимаются).
func (b *Bot) renderView(ctx context.Context, chat, msg int64, route string, v view) int64 {
	orig := v
	st := b.state(chat)
	b.mu.Lock()
	if route != "" {
		st.route = route
		for k, n := range st.notes {
			if covers(route, n.route) {
				delete(st.notes, k)
			}
		}
	}
	all := st.notesSorted()
	cur := st.route
	b.mu.Unlock()
	v.rows = badgeRows(v.rows, len(all), b.bannerOn(), cur)
	var notes []notice
	for _, n := range all { // уведомление об обновлении — отдельное сообщение, в баннере не дублируется
		if n.key != updateNoticeKey {
			notes = append(notes, n)
		}
	}
	if !b.bannerOn() {
		notes = nil // баннер выключен: экран не меняет высоту, о новом — счётчик на кнопке
	}
	user := ""
	if len(notes) > 0 || hasCrumb(v.text) {
		user = b.username(ctx)
	}
	v.text, v.asHTML = crumbify(user, v.text, v.asHTML)
	text, asHTML := compose(user, notes, v)
	return b.showRaw(ctx, chat, msg, text, v.rows, asHTML, orig)
}

// rerender перерисовывает открытое окно чата на месте; окна нет (или содержимое неизвестно) — ничего не шлёт.
func (b *Bot) rerender(ctx context.Context, chat int64) {
	st := b.state(chat)
	b.mu.Lock()
	p, v, has := st.panel, st.cur, st.hasCur
	b.mu.Unlock()
	if p <= 0 || !has || b.isDetached(chat, p) {
		return
	}
	b.renderView(ctx, chat, p, "", v)
}

// PostNotice — фоновая новость в чат БЕЗ нового сообщения. key — тема (повтор перезаписывает), route —
// экран, к которому она относится, text — HTML. Если открыт этот экран — новость не нужна (экран обновляет
// сам владелец через ShowRoute), иначе — баннер над текущим окном. Возвращает true, если баннер поставлен.
func (b *Bot) PostNotice(ctx context.Context, chat int64, key, route, text string) bool {
	if chat == 0 || key == "" || text == "" {
		return false
	}
	st := b.state(chat)
	b.mu.Lock()
	if covers(st.route, route) && st.panel > 0 { // экран открыт: в историю (прочитано), без баннера
		delete(st.notes, key)
		st.addFeed(notice{key: key, route: route, html: text, at: time.Now()})
		b.mu.Unlock()
		return false
	}
	if st.notes == nil {
		st.notes = map[string]notice{}
	}
	n := notice{key: key, route: route, html: text, at: time.Now()}
	if route == "debug" { // новости отладки не копятся: остаётся только последняя
		for k, o := range st.notes {
			if o.route == "debug" && k != key {
				delete(st.notes, k)
			}
		}
	}
	st.notes[key] = n
	st.addFeed(n)
	b.mu.Unlock()
	b.rerender(ctx, chat)
	return true
}

// ClearNotices убирает новости чата (route != "" — только этого экрана) и перерисовывает окно.
func (b *Bot) ClearNotices(ctx context.Context, chat int64, route string) {
	st := b.state(chat)
	b.mu.Lock()
	for k, n := range st.notes {
		if route == "" || n.route == route {
			delete(st.notes, k)
		}
	}
	b.mu.Unlock()
	b.rerender(ctx, chat)
}

// ShowRoute — свежее содержимое экрана route (сообщение доступа и т.п.). Запоминается для перехода по ссылке;
// если этот экран открыт в окне — окно правится на месте. Чужой экран не трогается, новых сообщений нет.
func (b *Bot) ShowRoute(ctx context.Context, chat int64, route, text string, asHTML bool, buttons [][][2]string) bool {
	st := b.state(chat)
	v := view{text, asHTML, toRows(buttons)}
	b.mu.Lock()
	if st.views == nil {
		st.views = map[string]view{}
	}
	st.views[route] = v
	// после перезапуска демона содержимое окна неизвестно — сессия занимает его (это её же сообщение)
	p, open := st.panel, st.route == route || (!st.hasCur && st.route == "")
	onRemote := st.route == remoteRoute && strings.HasPrefix(route, "access_")
	b.mu.Unlock()
	if p > 0 && onRemote && !b.isDetached(chat, p) { // доступ показан в шапке раздела — обновить его
		b.remoteScreen(ctx, chat, p)
		return true
	}
	if !open || p <= 0 || b.isDetached(chat, p) {
		return false
	}
	return b.renderView(ctx, chat, p, route, v) > 0
}

// goRoute открывает экран route в окне msg (переход по ссылке из баннера).
func (b *Bot) goRoute(ctx context.Context, chat, msg int64, route string) {
	st := b.state(chat)
	b.mu.Lock()
	v, ok := st.views[route]
	b.mu.Unlock()
	if sec := menu.ByID(strings.TrimPrefix(route, "m_")); strings.HasPrefix(route, "m_") && sec != "" {
		b.onButton(ctx, chat, msg, "m:"+sec) // «хлебная крошка»: раздел в том же окне
		return
	}
	switch {
	case route == "nc":
		b.noticeCenter(ctx, chat, msg, "")
	case route == "menu":
		b.setRoute(chat, "menu")
		b.mainMenu(ctx, chat, msg)
	case strings.HasPrefix(route, "access_") && b.Hooks.Opens != nil || route == remoteRoute:
		b.remoteScreen(ctx, chat, msg) // все открытые доступы — в шапке «🔓 Удалённый доступ»
	case ok:
		b.renderView(ctx, chat, msg, route, v)
	case route == "debug":
		b.setRoute(chat, "debug")
		b.ClearNotices(ctx, chat, "debug")
		b.debugStep(ctx, chat, msg, "xg", "")
	default:
		b.ClearNotices(ctx, chat, route)
		b.setRoute(chat, "menu")
		b.mainMenu(ctx, chat, msg)
	}
}

func (b *Bot) setRoute(chat int64, route string) {
	st := b.state(chat)
	b.mu.Lock()
	st.route = route
	b.mu.Unlock()
}

func (b *Bot) routeNow(chat int64) string {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return st.route
}

// onStartParam — «/start <параметр>» (ссылка из баннера): окно перерисовывается на месте.
func (b *Bot) onStartParam(ctx context.Context, chat int64, param string) {
	p := b.panelOf(chat)
	if p > 0 && b.isDetached(chat, p) {
		p = 0
	}
	if param == clearParam {
		if p > 0 && b.hasCur(chat) {
			b.ClearNotices(ctx, chat, "")
			return
		}
		b.ClearNotices(ctx, chat, "")
		b.liveMenu(ctx, chat, "")
		return
	}
	route, ok := strings.CutPrefix(param, "go_")
	if !ok || !startParamRe.MatchString(param) {
		route = "menu"
	}
	if p <= 0 {
		b.liveMenu(ctx, chat, "")
		p = b.panelOf(chat)
		if p <= 0 {
			return
		}
	}
	b.goRoute(ctx, chat, p, route)
}

func (b *Bot) hasCur(chat int64) bool {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return st.hasCur
}

// InWindow — сообщение msg сейчас окно меню чата (его правят только через ShowRoute, не напрямую).
func (b *Bot) InWindow(chat, msg int64) bool {
	return msg > 0 && msg == b.panelOf(chat) && !b.detachedMem(chat, msg)
}

// PostNoticeAll — новость всем разрешённым пользователям (личные чаты: chat ID = user ID).
func (b *Bot) PostNoticeAll(ctx context.Context, key, route, text string) {
	for _, id := range b.allowedIDs() {
		b.PostNotice(ctx, id, key, route, text)
	}
}

const feedMax = 25

// addFeed — запись в историю (под b.mu): та же тема поднимается наверх с новым временем, не копится.
func (st *chatState) addFeed(n notice) {
	out := []notice{n}
	for _, f := range st.feed {
		if f.key != n.key {
			out = append(out, f)
		}
	}
	if len(out) > feedMax {
		out = out[:feedMax]
	}
	st.feed = out
}

// bannerOn — показывать ли новости баннером сверху (bot.banner, по умолчанию включено).
func (b *Bot) bannerOn() bool {
	if b.Env == nil || b.Env.Cfg == nil {
		return true
	}
	v := strings.ToLower(b.Env.Cfg.Str("bot.banner", "on"))
	return v != "off" && v != "false" && v != "no" && v != "0"
}

// unread — число непрочитанных новостей чата.
func (b *Bot) unread(chat int64) int {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(st.notes)
}

// badgeRows — подписи со счётчиком: «🔔 Уведомления (N)» в главном меню; при выключенном баннере — «🏠 Меню · 🔔 N»
// на кнопке меню в остальных экранах.
func badgeRows(rows [][]button, n int, banner bool, route string) [][]button {
	out := make([][]button, len(rows))
	for i, r := range rows {
		out[i] = append([]button(nil), r...)
		for j, x := range out[i] {
			switch {
			case x.Data == "nc:" && n > 0:
				out[i][j].Text = fmt.Sprintf("🔔 Уведомления (%d)", n)
			case (x.Data == "nm:" || x.Data == "home:") && n > 0 && !banner && route != "nc":
				out[i][j].Text = fmt.Sprintf("🏠 Меню · 🔔 %d", n)
			}
		}
	}
	return out
}

// noticeCenter — «🔔 Уведомления»: история новостей, очистка, баннер вкл/выкл, настройки алертов.
func (b *Bot) noticeCenter(ctx context.Context, chat, msg int64, act string) {
	st := b.state(chat)
	switch act {
	case "clear":
		b.mu.Lock()
		st.feed, st.notes = nil, nil
		b.mu.Unlock()
	case "banner":
		on := !b.bannerOn()
		val := "off"
		if on {
			val = "on"
		}
		if b.Hooks.SetBanner != nil {
			if err := b.Hooks.SetBanner(on); err != nil {
				log.Printf("tg: настройка баннера не сохранена: %v", err)
			}
		}
		if b.Env != nil && b.Env.Cfg != nil {
			b.Env.Cfg.Set("bot.banner", val)
		}
	}
	b.mu.Lock()
	feed := append([]notice(nil), st.feed...)
	isNew := map[string]bool{}
	for k := range st.notes {
		isNew[k] = true
	}
	st.notes = nil // открыли — прочитано (история остаётся)
	b.mu.Unlock()
	user := ""
	if len(feed) > 0 {
		user = b.username(ctx)
	}
	var sb strings.Builder
	sb.WriteString("🔔 <b>Уведомления</b>")
	if len(isNew) > 0 {
		sb.WriteString(fmt.Sprintf(" (%d новых)", len(isNew)))
	}
	sb.WriteString("\n\n")
	if len(feed) == 0 {
		sb.WriteString("Пока уведомлений нет.")
	}
	budget := 3500 / max(len(feed), 1)
	for i, n := range feed {
		t := n.html
		if textx.Runes(t) > budget {
			first, _, _ := strings.Cut(stripTags(t), "\n")
			t = html.EscapeString(textx.TruncRunes(first, budget))
		}
		line := "<code>" + n.at.In(time.Local).Format("15:04") + "</code> " + t
		if isNew[n.key] {
			line = "🆕 " + line
		}
		if l := startLink(user, routeParam(n.route), "↗️"); l != "" {
			line = l + " " + line
		}
		if i > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(line)
	}
	var rows [][]button
	if len(feed) > 0 {
		rows = append(rows, []button{{"🧹 Очистить", "nc:clear"}})
	}
	lbl := "📌 Баннер сверху: выкл"
	if b.bannerOn() {
		lbl = "📌 Баннер сверху: вкл"
	}
	rows = append(rows, []button{{lbl, "nc:banner"}})
	if b.Hooks.Notify != nil {
		rows = append(rows, []button{{"⚙️ Настройки алертов", "w:nf:"}})
	}
	rows = append(rows, []button{{"◀️ Назад", "nm:"}, {"🏠 Меню", "nm:"}})
	b.renderView(ctx, chat, msg, "nc", view{sb.String(), true, rows})
}

// ---------- «хлебные крошки» ----------

const ncTitle = "🔔 Уведомления"

// crumbRoute — адрес для ссылки на сегмент пути ("" — сегмент не раздел).
func crumbRoute(seg string) string {
	if seg == ncTitle {
		return "nc"
	}
	if id := menu.IDs[seg]; id != "" {
		return "m_" + id
	}
	return ""
}

// splitCrumb — путь «A › B › C» из первой строки экрана (теги <b> не мешают); nil — строка не путь.
func splitCrumb(text string) (segs []string, rest string) {
	first, rest, _ := strings.Cut(text, "\n")
	plain := html.UnescapeString(tagRe.ReplaceAllString(first, ""))
	segs = strings.Split(plain, " › ")
	if crumbRoute(strings.TrimSpace(segs[0])) == "" || len(segs) == 1 && strings.TrimSpace(segs[0]) == ncTitle {
		return nil, ""
	}
	for i := range segs {
		segs[i] = strings.TrimSpace(segs[i])
	}
	return segs, rest
}

func hasCrumb(text string) bool { s, _ := splitCrumb(text); return s != nil }

// crumbify превращает первую строку-путь в HTML: родители — ссылки /start go_<адрес> (без имени бота — простым
// текстом), текущий раздел — жирным. Простой текст ниже экранируется (итог — HTML), HTML — не трогается.
func crumbify(user, text string, asHTML bool) (string, bool) {
	segs, rest := splitCrumb(text)
	if segs == nil {
		return text, asHTML
	}
	if !asHTML {
		rest = html.EscapeString(rest)
	}
	parts := make([]string, len(segs))
	for i, sg := range segs {
		e := html.EscapeString(sg)
		switch {
		case i == len(segs)-1:
			parts[i] = "<b>" + e + "</b>"
		default:
			if l := startLink(user, routeParam(crumbRoute(sg)), e); l != "" {
				parts[i] = l
			} else {
				parts[i] = e
			}
		}
	}
	out := strings.Join(parts, " › ")
	if strings.Contains(text, "\n") {
		out += "\n" + rest
	}
	return out, true
}
