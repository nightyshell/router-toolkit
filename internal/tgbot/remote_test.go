package tgbot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

type remoteFake struct {
	opens            []OpenAccess
	closed, extended []string
	refreshed        int
	cp               bool
}

func remoteBot(t *testing.T, m *mockTG, f *remoteFake) *Bot {
	b := newTestBot(t, m)
	b.Hooks.Opens = func() []OpenAccess { return append([]OpenAccess(nil), f.opens...) }
	b.Hooks.Apps = func() []AppInfo {
		return []AppInfo{{ID: "keenetic", Name: "Веб-интерфейс роутера (NDMS)", Port: 80, Running: true, HTTP: true},
			{ID: "ssh", Name: "SSH Entware (dropbear)", Port: 222, Running: true}, {ID: "adg", Name: "AdGuard Home", Port: 3000, Running: true}, {ID: "tr", Name: "Transmission", Port: 9091}}
	}
	b.Hooks.RemoteHeader = func() string {
		if len(f.opens) == 0 {
			return ""
		}
		return `✅ <b>Доступ открыт: Веб</b>` + "\n" + `✅ <a href="https://a.example.com/?k=K&amp;x=1">🇷🇺 CloudPub — работает из РФ</a>` +
			"\n<blockquote expandable>❌ serveo — не поднялся: HTTP 503 Service Unavailable</blockquote>"
	}
	b.Hooks.AccessClose = func(app string) bool { f.closed = append(f.closed, app); f.opens = nil; return true }
	b.Hooks.AccessExtend = func(app string, d time.Duration) bool { f.extended = append(f.extended, app); return d == time.Hour }
	b.Hooks.AccessRefresh = func(string) bool { f.refreshed++; return true }
	b.Hooks.CloudPub = func() (bool, string) { return f.cp, "" }
	return b
}

func labels(c call) string {
	var s []string
	for _, x := range buttonsOf(c) {
		s = append(s, x.Text+"="+x.Data)
	}
	return strings.Join(s, " | ")
}

func TestRemoteClosedScreen(t *testing.T) {
	m := newMock(t)
	b := remoteBot(t, m, &remoteFake{})
	b.liveMenu(context.Background(), 1, "")
	b.onButton(context.Background(), 1, b.panelOf(1), "m:"+menu.Remote)
	e, _ := m.last("editMessageText")
	txt, kb := e.Form["text"], labels(e)
	if e.Form["parse_mode"] != "HTML" || !strings.Contains(txt, "🔒 <b>Из интернета сейчас всё закрыто</b>") ||
		!strings.Contains(txt, "\n\nЛокальные сервисы:\n• Web-интерфейс <code>:80</code>\n• SSH <code>:222</code>\n• AdGuard Home <code>:3000</code>") ||
		strings.Contains(txt, "NDMS") || strings.Contains(txt, "dropbear") || strings.Contains(txt, "Transmission") ||
		strings.Contains(txt, "▶") {
		t.Fatalf("текст: %q", txt)
	}
	if !strings.Contains(kb, "🔓 Открыть доступ=c:remote_open") || !strings.Contains(kb, "⚙️ Настройка доступа=rs:") ||
		strings.Contains(kb, "Веб-приложения") || strings.Contains(kb, "Открытые доступы") || strings.Contains(kb, "CloudPub") ||
		strings.Contains(kb, "Закрыть") {
		t.Fatalf("кнопки: %s", kb)
	}
}

func TestRemoteOpenScreenAndSettings(t *testing.T) {
	m := newMock(t)
	f := &remoteFake{opens: []OpenAccess{{App: "web", Title: "Веб", Kind: "туннели: 2 из 5", Expires: time.Now().Add(time.Hour)}}}
	b := remoteBot(t, m, f)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	p := b.panelOf(1)
	b.onButton(ctx, 1, p, "m:"+menu.Remote)
	e, _ := m.last("editMessageText")
	txt, kb := e.Form["text"], labels(e)
	if !strings.Contains(txt, `<a href="https://a.example.com/?k=K&amp;x=1">🇷🇺 CloudPub`) || !strings.Contains(txt, "<blockquote expandable>") ||
		strings.Contains(txt, "DOCTYPE") || strings.Contains(txt, "всё закрыто") {
		t.Fatalf("шапка: %q", txt)
	}
	if strings.Contains(kb, "Открыть доступ") || !strings.Contains(kb, "⛔ Закрыть доступ=rk:") || !strings.Contains(kb, "⚙️ Настройка доступа=rs:") {
		t.Fatalf("кнопки: %s", kb)
	}
	b.onButton(ctx, 1, p, "rs:")
	e, _ = m.last("editMessageText")
	kb = labels(e)
	for _, w := range []string{"⏳ Продлить доступ на 1 час=rx:", "🔄 Обновить ссылки=rr:", "➕ Открыть ещё сервис=c:remote_open",
		"🇷🇺 CloudPub: не подключён=w:cp:", "◀️ Назад=m:" + menu.Remote} {
		if !strings.Contains(kb, w) {
			t.Fatalf("нет %q: %s", w, kb)
		}
	}
	b.onButton(ctx, 1, p, "rx:")
	b.onButton(ctx, 1, p, "rr:")
	if len(f.extended) != 1 || f.refreshed != 1 {
		t.Fatalf("продление/обновление: %v %d", f.extended, f.refreshed)
	}
	b.onButton(ctx, 1, p, "rk:") // один доступ — закрывается сразу
	if len(f.closed) != 1 || !strings.Contains(lastEditText(m), "всё закрыто") {
		t.Fatalf("закрытие: %v %q", f.closed, lastEditText(m))
	}
	if m.count("sendMessage") != 1 {
		t.Fatal("всё в одном окне")
	}
}

func TestRemoteCloseAskWhenSeveral(t *testing.T) {
	m := newMock(t)
	f := &remoteFake{opens: []OpenAccess{{App: "ssh", Title: "SSH", Kind: "порт на WAN", Detail: ":222"}, {App: "web", Title: "Веб", Kind: "туннели: 1 из 5"}}}
	b := remoteBot(t, m, f)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	b.onButton(ctx, 1, b.panelOf(1), "rk:")
	kb := labels(func() call { c, _ := m.last("editMessageText"); return c }())
	if !strings.Contains(kb, "SSH=rk:ssh") || !strings.Contains(kb, "Веб=rk:web") || !strings.Contains(kb, "⛔ Закрыть все=rk:*") {
		t.Fatalf("выбор: %s", kb)
	}
}

func TestAccessNoticeSuppressedOnRemoteScreen(t *testing.T) {
	m := newMock(t)
	f := &remoteFake{opens: []OpenAccess{{App: "web", Title: "Веб", Kind: "туннели: 1 из 5"}}}
	b := remoteBot(t, m, f)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	b.onButton(ctx, 1, b.panelOf(1), "m:"+menu.Remote)
	if b.PostNotice(ctx, 1, "rot:access:web", "access_web", "🔄 x") {
		t.Fatal("доступ уже в шапке — баннер не нужен")
	}
	n := m.count("editMessageText")
	if !b.ShowRoute(ctx, 1, "access_web", "y", true, nil) || m.count("editMessageText") != n+1 || strings.Contains(lastEditText(m), "blockquote expandable><a") {
		t.Fatal("обновление доступа перерисовывает раздел на месте")
	}
	// с другого экрана ↗️ ведёт в раздел
	b.onButton(ctx, 1, b.panelOf(1), "nm:")
	b.PostNotice(ctx, 1, "rot:access:web", "access_web", "🔄 x")
	b.onText(ctx, 1, 700, "/start go_access_web")
	if !strings.Contains(lastEditText(m), "Доступ открыт: Веб") || strings.Contains(lastEditText(m), "🔄 x") {
		t.Fatalf("переход: %q", lastEditText(m))
	}
}
