package tgbot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendSilentDisablesNotification(t *testing.T) {
	var method, chat, silent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		method = r.URL.Path
		chat, silent = r.FormValue("chat_id"), r.FormValue("disable_notification")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7}}`))
	}))
	defer srv.Close()
	b := &Bot{APIBase: srv.URL, Token: "tok", hc: srv.Client()}
	id, err := b.SendSilent(context.Background(), 42, "🔄 test")
	if err != nil || id != 7 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	if method != "/bottok/sendMessage" || chat != "42" || silent != "true" {
		t.Fatalf("method=%q chat=%q disable_notification=%q", method, chat, silent)
	}
	if !b.isDetached(42, 7) {
		t.Fatal("silent message should be detached from the live menu")
	}
}

func TestURLButtonJSON(t *testing.T) {
	got := markup(toRows([][][2]string{{{"🌐 pinggy", "url:https://a.example.com/?k=x&y=1"}, {"Меню", "nm:"}}}))
	want := `{"inline_keyboard":[[{"text":"🌐 pinggy","url":"https://a.example.com/?k=x\u0026y=1"},{"text":"Меню","callback_data":"nm:"}]]}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

type formRec struct{ forms []map[string]string }

func (f *formRec) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		m := map[string]string{"path": r.URL.Path}
		for k := range r.Form {
			m[k] = r.FormValue(k)
		}
		f.forms = append(f.forms, m)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTMLSendAndEdit(t *testing.T) {
	rec := &formRec{}
	srv := rec.server(t)
	b := &Bot{APIBase: srv.URL, Token: "tok", hc: srv.Client()}
	btns := [][][2]string{{{"🌐 srv.us", "url:https://b.example.com/"}}}
	if id := b.EditDetachedHTML(1, 5, "<b>x</b>", btns, true); id != 5 {
		t.Fatalf("id=%d", id)
	}
	if _, err := b.SendSilentHTML(context.Background(), 1, "<b>y</b>", btns); err != nil {
		t.Fatal(err)
	}
	b.EditDetached(1, 5, "plain <x>", nil, false)
	if len(rec.forms) != 3 {
		t.Fatalf("calls: %v", rec.forms)
	}
	e, s, p := rec.forms[0], rec.forms[1], rec.forms[2]
	if e["path"] != "/bottok/editMessageText" || e["parse_mode"] != "HTML" || !strings.Contains(e["link_preview_options"], "is_disabled") || !strings.Contains(e["reply_markup"], `"url":"https://b.example.com/"`) ||
		strings.Contains(e["reply_markup"], "callback_data") {
		t.Fatalf("edit: %v", e)
	}
	if s["parse_mode"] != "HTML" || s["disable_notification"] != "true" || !strings.Contains(s["reply_markup"], `"callback_data":"nm:"`) {
		t.Fatalf("silent: %v", s)
	}
	if _, ok := p["parse_mode"]; ok {
		t.Fatalf("plain edit must not set parse_mode: %v", p)
	}
}
