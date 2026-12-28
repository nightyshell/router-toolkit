package tgbot

import (
	"context"
	"strings"
	"testing"
)

func TestStrangerMenuNoSpamAndDeleted(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	b := e.b
	for i := 0; i < 3; i++ {
		b.dispatch(ctx, msgFrom(tAdm, tAdm, "/menu"))
	}
	replies, dels := 0, 0
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "2002" && strings.Contains(c.Form["text"], "Запрос отправлен") {
			replies++
		}
	}
	for _, c := range e.m.callsOf("deleteMessage") {
		if c.Form["chat_id"] == "2002" {
			dels++
		}
	}
	if replies != 1 || dels != 3 {
		t.Fatalf("ответов %d (нужно 1), удалено команд %d (нужно 3)", replies, dels)
	}
}

func TestDebugNoticesDoNotPileUp(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	b := e.b
	b.PostNotice(ctx, tOwner, "dbg:restore", "debug", "Восстановлен доступ для отладки")
	b.PostNotice(ctx, tOwner, "rot:debug", "debug", "Обновились адреса отладки")
	st := b.state(tOwner)
	b.mu.Lock()
	n := len(st.notes)
	_, old := st.notes["dbg:restore"]
	b.mu.Unlock()
	if n != 1 || old {
		t.Fatalf("новостей отладки %d, старая осталась=%v", n, old)
	}
}
