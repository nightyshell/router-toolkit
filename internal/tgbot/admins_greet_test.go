package tgbot

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

func greetID(t *testing.T, e *admEnv) string {
	t.Helper()
	for _, c := range e.m.callsOf("sendMessage") {
		if strings.Contains(c.Form["text"], "дал вам доступ") {
			if !strings.Contains(c.Form["reply_markup"], "ng:") {
				t.Fatalf("кнопка приветствия: %s", c.Form["reply_markup"])
			}
		}
	}
	return ""
}

func TestAdminsGreetingBecomesMenu(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	b.sendPlain(ctx, tAdm, "👑 Владелец дал вам доступ администратора к боту этого роутера. Отправьте /start, чтобы открыть меню.")
	greetID(t, e)
	st := b.state(tAdm)
	if len(st.greetMsg) != 1 {
		t.Fatalf("приветствие не запомнено: %v", st.greetMsg)
	}
	id := st.greetMsg[0]
	// кнопка «Меню» под приветствием: оно само становится меню
	b.Allowed[tAdm] = true
	u := cb(tAdm, id, "ng:")
	u.Callback.From.ID = tAdm
	b.dispatch(ctx, u)
	edited := false
	for _, c := range e.m.callsOf("editMessageText") {
		if c.Form["message_id"] == itoa64(id) {
			edited = true
		}
	}
	if !edited || b.panelOf(tAdm) != id {
		t.Fatalf("приветствие не стало меню: edited=%v panel=%d id=%d", edited, b.panelOf(tAdm), id)
	}
	if len(b.state(tAdm).greetMsg) != 0 {
		t.Fatal("приветствие осталось в списке")
	}

	// /start удаляет приветствие
	e = newAdmEnv(t, "")
	b = e.b
	b.sendPlain(ctx, tAdm, "👑 Владелец дал вам доступ администратора к боту этого роутера. Отправьте /start, чтобы открыть меню.")
	id = b.state(tAdm).greetMsg[0]
	b.Allowed[tAdm] = true
	b.dispatch(ctx, msgFrom(tAdm, tAdm, "/start"))
	del := false
	for _, c := range e.m.callsOf("deleteMessage") {
		if c.Form["message_id"] == itoa64(id) {
			del = true
		}
	}
	if !del {
		t.Fatal("/start не удалил приветствие")
	}
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }
