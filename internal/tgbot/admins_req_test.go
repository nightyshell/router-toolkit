package tgbot

import (
	"context"
	"strings"
	"testing"
)

func TestAdminsAccessRequest(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	u := msgFrom(tAdm, tAdm, "/start")
	u.Message.From.FirstName = "Guest"
	u.Message.From.Username = "guest_fake"
	b.dispatch(ctx, u)
	b.dispatch(ctx, u)
	replies, notes := 0, 0
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "2002" && strings.Contains(c.Form["text"], "Запрос отправлен владельцу") {
			replies++
		}
		if c.Form["chat_id"] == "1001" && strings.Contains(c.Form["text"], "хочет доступ") {
			notes++
			if !strings.Contains(c.Form["reply_markup"], "w:adq:2002") || !strings.Contains(c.Form["reply_markup"], "w:adi:2002") {
				t.Fatalf("кнопки запроса: %s", c.Form["reply_markup"])
			}
		}
	}
	if replies != 1 || notes != 1 {
		t.Fatalf("ответов %d, уведомлений %d", replies, notes)
	}
	if b.allowed(tAdm) {
		t.Fatal("посторонний получил доступ")
	}
	// экран администраторов показывает запрос
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	r, _ := e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Запросы доступа") || !strings.Contains(r.Form["reply_markup"], "w:adq:2002") {
		t.Fatalf("экран: %v", r.Form)
	}
	// администратор не может одобрить
	// владелец: сделать администратором → подтверждение → срок
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adq:2002"))
	r, _ = e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Вы уверены") || !strings.Contains(r.Form["text"], "guest_fake") {
		t.Fatalf("подтверждение: %s", r.Form["text"])
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ady:"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:0"))
	if !b.AdmActive(tAdm) {
		t.Fatal("не добавлен по запросу")
	}

	// игнорировать
	b.dispatch(ctx, msgFrom(tAdm2, tAdm2, "привет"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adi:2003"))
	if b.allowed(tAdm2) {
		t.Fatal("игнорированный получил доступ")
	}
}
