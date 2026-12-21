package tgbot

import (
	"context"
	"net/http"
	"net/http/httptest"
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
