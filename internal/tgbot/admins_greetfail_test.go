package tgbot

import (
	"context"
	"strings"
	"testing"
	"time"
)

func waitOwnerNotice(e *admEnv) string {
	for i := 0; i < 100; i++ {
		for _, c := range e.m.callsOf("sendMessage") {
			if c.Form["chat_id"] == "1001" && strings.Contains(c.Form["text"], "Не удалось написать") {
				return c.Form["text"]
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return ""
}

func TestAdminsGreetingChatNotFoundTellsOwner(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	e.m.mu.Lock()
	e.m.res = map[string]string{"getMe": `{"username":"fake_router_bot"}`}
	e.m.fail = func(c call) string {
		if c.Method == "sendMessage" && c.Form["chat_id"] == "2002" {
			return "Bad Request: chat not found"
		}
		return ""
	}
	e.m.mu.Unlock()

	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	st := b.state(tOwner)
	b.mu.Lock()
	st.admCand = &admCand{ID: tAdm, Name: "Тест"}
	b.mu.Unlock()
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:0"))
	if !b.AdmActive(tAdm) {
		t.Fatal("доступ должен быть выдан")
	}
	txt := waitOwnerNotice(e)
	if txt == "" {
		t.Fatal("владелец не получил сообщение о недоставленном приветствии")
	}
	for _, w := range []string{"Тест", "ещё не запускал бота", "Доступ уже выдан", "https://t.me/fake_router_bot"} {
		if !strings.Contains(txt, w) {
			t.Fatalf("нет %q в %q", w, txt)
		}
	}
	for _, c := range e.m.callsOf("editMessageText") {
		if strings.Contains(c.Form["text"], "Администратор добавлен") && strings.Contains(strings.ToLower(c.Form["text"]), "уведомл") {
			t.Fatalf("успех утверждает уведомление: %s", c.Form["text"])
		}
	}

	// успешная отправка — владельцу ничего дополнительно не пишем
	e2 := newAdmEnv(t, "")
	e2.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	st2 := e2.b.state(tOwner)
	e2.b.mu.Lock()
	st2.admCand = &admCand{ID: tAdm2, Name: "Второй"}
	e2.b.mu.Unlock()
	e2.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:0"))
	time.Sleep(300 * time.Millisecond)
	if waitOwnerNotice(e2) != "" {
		t.Fatal("лишнее сообщение владельцу при успешной отправке")
	}
}

func TestAdminsExpiryNoticeBlockedTellsOwner(t *testing.T) {
	e := newAdmEnv(t, "")
	e.m.mu.Lock()
	e.m.fail = func(c call) string {
		if c.Method == "sendMessage" && c.Form["chat_id"] == "2002" {
			return "Forbidden: bot was blocked by the user"
		}
		return ""
	}
	e.m.mu.Unlock()
	e.b.admNotifyExpired([]adminRec{{ID: tAdm, Name: "Тест"}})
	txt := waitOwnerNotice(e)
	if !strings.Contains(txt, "окончании срока") {
		t.Fatalf("нет сообщения владельцу: %q", txt)
	}
}
