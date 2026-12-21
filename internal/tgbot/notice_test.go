package tgbot

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestComposePlainEscapedWithBanner(t *testing.T) {
	at := time.Date(2026, 12, 21, 20, 19, 0, 0, time.Local)
	n := []notice{{key: "rot:debug", route: "debug", html: "🔄 Адреса <b>обновились</b>", at: at}}
	got, asHTML := compose("rtkbot", n, view{text: "Меню: a<b & c>", asHTML: false})
	if !asHTML {
		t.Fatal("с баннером экран — всегда HTML")
	}
	want := `<blockquote expandable><a href="https://t.me/rtkbot?start=go_debug">↗️</a> 20:19 🔄 Адреса <b>обновились</b>` +
		"\n" + `<a href="https://t.me/rtkbot?start=notif_clear">✕ Скрыть</a></blockquote>` + "\nМеню: a&lt;b &amp; c&gt;"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestComposeHTMLScreenAndNoUsername(t *testing.T) {
	n := []notice{{key: "k", route: "access_web", html: "x &amp; y"}}
	got, asHTML := compose("", n, view{text: "<b>Экран</b>", asHTML: true})
	if !asHTML || got != "<blockquote expandable>x &amp; y</blockquote>\n<b>Экран</b>" {
		t.Fatalf("без имени бота ссылок нет, HTML экран — как есть: %q", got)
	}
	if got, h := compose("bot", nil, view{text: "a<b", asHTML: false}); got != "a<b" || h {
		t.Fatal("без новостей экран не меняется")
	}
}

func TestRouteParamRules(t *testing.T) {
	if routeParam("access_web-ui") != "go_access_web-ui" || routeParam("m:Раздел") != "" || routeParam("") != "" ||
		routeParam(strings.Repeat("a", 70)) != "" {
		t.Fatal("параметр /start: 1–64 символа [A-Za-z0-9_-]")
	}
}

func lastEditText(m *mockTG) string {
	c, _ := m.last("editMessageText")
	return c.Form["text"]
}

func TestRepeatedRotationsOneBannerNoMessages(t *testing.T) {
	m := newMock(t)
	m.res = map[string]string{"getMe": `{"username":"rtkbot"}`}
	b := newTestBot(t, m)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	panel := b.panelOf(1)
	for i, u := range []string{"a1", "a2", "a3"} { // три смены с интервалом — одна запись
		if !b.PostNotice(ctx, 1, "rot:access:web", "access_web", "🔄 ссылка "+u) {
			t.Fatalf("смена %d: баннер не поставлен", i)
		}
	}
	if n := m.count("sendMessage"); n != 1 {
		t.Fatalf("новые сообщения: %d (ждём только само меню)", n)
	}
	if m.count("getMe") != 1 {
		t.Fatalf("getMe должен вызываться один раз: %d", m.count("getMe"))
	}
	e, _ := m.last("editMessageText")
	txt := e.Form["text"]
	if e.Form["message_id"] != itoa(panel) || e.Form["parse_mode"] != "HTML" || !strings.Contains(e.Form["link_preview_options"], "is_disabled") ||
		!strings.HasPrefix(txt, `<blockquote expandable><a href="https://t.me/rtkbot?start=go_access_web">↗️</a> `+time.Now().Format("15:04")[:3]) ||
		!strings.Contains(txt, "🔄 ссылка a3\n<a href=\"https://t.me/rtkbot?start=notif_clear\">✕ Скрыть</a></blockquote>") ||
		strings.Contains(txt, "a1") || strings.Contains(txt, "a2") || strings.Count(txt, "<blockquote") != 1 {
		t.Fatalf("баннер: %q", txt)
	}
	if len(buttonsOf(e)) == 0 {
		t.Fatal("кнопки меню должны остаться")
	}
}

func TestStartRouteAndSuppressionAndClear(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Username = "rtkbot"
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	panel := b.panelOf(1)
	btns := [][][2]string{{{"🔄 Обновить", "ar:web"}}}
	if b.ShowRoute(ctx, 1, "access_web", "<b>Доступ</b> v1", true, btns) {
		t.Fatal("открыт другой экран — окно не трогаем")
	}
	if strings.Contains(m.dump(), "Доступ") {
		t.Fatal("экран доступа не должен затирать меню")
	}
	b.PostNotice(ctx, 1, "rot:access:web", "access_web", "🔄 новые ссылки")
	b.PostNotice(ctx, 1, "rot:debug", "debug", "🔄 отладка")

	b.onText(ctx, 1, 555, "/start go_access_web")
	d, _ := m.last("deleteMessage")
	if d.Form["message_id"] != "555" {
		t.Fatalf("сообщение /start не удалено: %v", d.Form)
	}
	e, _ := m.last("editMessageText")
	if e.Form["message_id"] != itoa(panel) || !strings.Contains(e.Form["text"], "<b>Доступ</b> v1") ||
		strings.Contains(e.Form["text"], "новые ссылки") || !strings.Contains(e.Form["text"], "отладка") {
		t.Fatalf("переход: новость доступа снята, отладки — осталась: %q", e.Form["text"])
	}
	edits := m.count("editMessageText")
	if b.PostNotice(ctx, 1, "rot:access:web", "access_web", "🔄 ещё") || m.count("editMessageText") != edits {
		t.Fatal("пользователь на экране доступа — баннера нет")
	}
	if !b.ShowRoute(ctx, 1, "access_web", "<b>Доступ</b> v2", true, btns) || !strings.Contains(lastEditText(m), "v2") {
		t.Fatal("открытый экран доступа обновляется на месте")
	}

	b.onText(ctx, 1, 556, "/start notif_clear")
	if d, _ := m.last("deleteMessage"); d.Form["message_id"] != "556" {
		t.Fatal("/start notif_clear не удалено")
	}
	if strings.Contains(lastEditText(m), "blockquote") || !strings.Contains(lastEditText(m), "v2") {
		t.Fatalf("после ✕ — тот же экран без баннера: %q", lastEditText(m))
	}
	if m.count("sendMessage") != 1 {
		t.Fatalf("новых сообщений быть не должно: %d", m.count("sendMessage"))
	}
}

func TestBoundScreenDoesNotOverwriteOtherScreen(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	panel := b.panelOf(1)
	s := &tgScreen{b: b, chat: 1, ui: &tgUI{b: b, chat: 1, msg: panel}}
	s.Bind("access_web")
	s.UpdateHTML("<b>Доступ</b> 1", nil)
	if !strings.Contains(lastEditText(m), "Доступ</b> 1") {
		t.Fatal("экран сессии в окне обновляется")
	}
	b.onButton(ctx, 1, panel, "nm:") // «🏠 Меню» в окне — то же окно, не новое сообщение
	if m.count("sendMessage") != 1 || b.routeNow(1) != "menu" {
		t.Fatalf("«Меню» под окном: %d сообщений, экран %q", m.count("sendMessage"), b.routeNow(1))
	}
	n := m.count("editMessageText")
	s.UpdateHTML("<b>Доступ</b> 2", nil)
	if m.count("editMessageText") != n || m.count("sendMessage") != 1 {
		t.Fatal("ушли с экрана доступа — его обновления не трогают меню и не шлют сообщений")
	}
	b.onText(ctx, 1, 557, "/start go_access_web")
	if !strings.Contains(lastEditText(m), "Доступ</b> 2") {
		t.Fatalf("по ссылке — свежий экран доступа: %q", lastEditText(m))
	}
}

func TestBareStartReplacesOldMenu(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	old := b.panelOf(1)
	b.onText(ctx, 1, 600, "/start")
	if b.panelOf(1) == old || !strings.Contains(m.dump(), "message_id:"+itoa(old)) {
		t.Fatal("старое меню удаляется при /start")
	}
}
