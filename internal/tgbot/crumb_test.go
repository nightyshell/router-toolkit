package tgbot

import (
	"context"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

func TestCrumbifyLinksAndFallback(t *testing.T) {
	txt := menu.Breadcrumb(menu.Remote) + " › ⚙️ Настройка доступа\nтело a<b & c>"
	got, h := crumbify("rtkbot", txt, false)
	want := `<a href="https://t.me/rtkbot?start=go_m_rules">🛡 Сетевые правила</a> › ` +
		`<a href="https://t.me/rtkbot?start=go_m_domain">🌍 Доменное имя и доступ</a> › ` +
		`<a href="https://t.me/rtkbot?start=go_m_remote">🔓 Удалённый доступ</a> › <b>⚙️ Настройка доступа</b>` +
		"\nтело a&lt;b &amp; c&gt;"
	if !h || got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	got, _ = crumbify("", menu.Breadcrumb(menu.Remote)+"\n<b>x</b> &amp;", true)
	if got != "🛡 Сетевые правила › 🌍 Доменное имя и доступ › <b>🔓 Удалённый доступ</b>\n<b>x</b> &amp;" {
		t.Fatalf("без имени бота / HTML без двойного экранирования: %q", got)
	}
	if got, _ := crumbify("b", menu.Rules+"\nx", false); got != "<b>🛡 Сетевые правила</b>\nx" {
		t.Fatalf("верхний уровень: %q", got)
	}
	if got, h := crumbify("b", "Главное меню\na<b", false); got != "Главное меню\na<b" || h {
		t.Fatal("не путь — без изменений")
	}
	for _, id := range menu.IDs {
		if routeParam("m_"+id) == "" {
			t.Fatalf("недопустимый параметр /start: %s", id)
		}
	}
}

func TestCrumbDeepLinkOpensSection(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Username = "rtkbot"
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	p := b.panelOf(1)
	b.onButton(ctx, 1, p, "m:"+menu.Domain)
	e, _ := m.last("editMessageText")
	if e.Form["parse_mode"] != "HTML" || !strings.HasPrefix(e.Form["text"], `<a href="https://t.me/rtkbot?start=go_m_rules">🛡 Сетевые правила</a> › <b>🌍 Доменное имя и доступ</b>`) {
		t.Fatalf("крошки раздела: %q", e.Form["text"])
	}
	b.PostNotice(ctx, 1, "k", "debug", "🔄 <b>x</b>")
	if !strings.HasPrefix(lastEditText(m), "<blockquote expandable>") || !strings.Contains(lastEditText(m), `start=go_m_rules">🛡 Сетевые правила</a>`) {
		t.Fatalf("баннер + крошки: %q", lastEditText(m))
	}
	b.onText(ctx, 1, 800, "/start go_m_rules")
	d, _ := m.last("deleteMessage")
	e, _ = m.last("editMessageText")
	if d.Form["message_id"] != "800" || e.Form["message_id"] != itoa(p) || !strings.Contains(e.Form["text"], "<b>🛡 Сетевые правила</b>") ||
		!strings.Contains(labels(e), "m:"+menu.Domain) {
		t.Fatalf("переход по крошке: %q", e.Form["text"])
	}
	b.onText(ctx, 1, 801, "/start go_nc")
	if !strings.Contains(lastEditText(m), "🔔 <b>Уведомления</b>") {
		t.Fatalf("go_nc: %q", lastEditText(m))
	}
	if m.count("sendMessage") != 1 {
		t.Fatal("всё в одном окне")
	}
}
