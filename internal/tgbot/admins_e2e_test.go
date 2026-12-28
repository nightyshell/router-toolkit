package tgbot

import (
	"context"
	"strings"
	"testing"
)

func TestAdminsInviteE2EDispatch(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	b := e.b
	b.Username = "fake_router_bot"
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:3h"))
	code, _ := inviteFromScreen(t, e)
	b.dispatch(ctx, startInvite(tAdm, code))
	var conf string
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "1001" && strings.Contains(c.Form["text"], "ссылку-приглашение") {
			conf = c.Form["reply_markup"]
		}
	}
	if conf == "" || !strings.Contains(conf, "w:aik:"+code) {
		t.Fatalf("подтверждение владельцу: %s", conf)
	}
	n0 := len(e.m.all())
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:aik:"+code))
	if !b.AdmActive(tAdm) {
		t.Fatal("после Да администратор не добавлен")
	}
	for _, c := range e.m.all()[n0:] {
		if strings.Contains(c.Form["reply_markup"], "w:adt:") {
			t.Fatalf("после Да снова выбор срока: %s %s", c.Method, c.Form["text"])
		}
		t.Logf("%s chat=%s text=%q", c.Method, c.Form["chat_id"], c.Form["text"])
	}
}

func TestAdminsInviteSecondMessageAndRequest(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	b := e.b
	b.Username = "fake_router_bot"
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:3h"))
	code, _ := inviteFromScreen(t, e)
	b.dispatch(ctx, startInvite(tAdm, code))
	b.dispatch(ctx, msgFrom(tAdm, tAdm, "ну что там?"))
	notes := 0
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "1001" && strings.Contains(c.Form["text"], "хочет доступ") {
			notes++
		}
	}
	if notes != 0 {
		t.Fatal("второе сообщение приглашённого создало запрос доступа")
	}
	// даже если запрос как-то появился, «сделать администратором» берёт срок приглашения
	b.amu.Lock()
	b.reqs = append(b.reqs, accessReq{ID: tAdm, Name: "Гость", User: "fake_guest"})
	b.amu.Unlock()
	n0 := len(e.m.all())
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adq:2002"))
	if !b.AdmActive(tAdm) {
		t.Fatal("не добавлен")
	}
	for _, c := range e.m.all()[n0:] {
		if strings.Contains(c.Form["reply_markup"], "w:adt:") {
			t.Fatal("снова спрошен срок")
		}
	}
	l := e.saved(t)
	if len(l) != 1 || l[0].Until != tBase+3*3600 {
		t.Fatalf("срок приглашения не применён: %+v", l)
	}
}

func TestAdminsListButtonsAndDetails(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, `{"list":[{"id":2002,"user":"fake_nick"}]}`)
	b := e.b
	b.LoadAdmins()
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	c, _ := e.m.last("editMessageText")
	mk := c.Form["reply_markup"]
	if !strings.Contains(mk, "w:adu:2002") || !strings.Contains(mk, "@fake_nick") || strings.Contains(mk, "Закрыть доступ") || strings.Contains(mk, "w:ads:") {
		t.Fatalf("список: %s", mk)
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adu:2002"))
	c, _ = e.m.last("editMessageText")
	mk = c.Form["reply_markup"]
	for _, w := range []string{"⏸ Приостановить", "⏳ Изменить срок", "🗑 Удалить", "◀️ Назад", "w:ads:2002", "w:atd:2002"} {
		if !strings.Contains(mk, w) {
			t.Fatalf("нет %q: %s", w, mk)
		}
	}
	// администратор открывает подробности без действий
	b.dispatch(ctx, cbFrom(tAdm, tAdm, "w:adu:2002"))
	c, _ = e.m.last("editMessageText")
	if strings.Contains(c.Form["reply_markup"], "w:ads:") || !strings.Contains(c.Form["text"], "fake_nick") {
		t.Fatalf("подробности для администратора: %v", c.Form)
	}
	// изменить срок
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:atd:2002"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:1d"))
	if l := e.saved(t); len(l) != 1 || l[0].Until != tBase+86400 {
		t.Fatalf("срок не изменён: %+v", l)
	}
}

func TestAdminsInviteOpenedByAllowedNoExtraMessage(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	b := e.b
	b.Username = "fake_router_bot"
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:0"))
	code, _ := inviteFromScreen(t, e)
	n0 := len(e.m.callsOf("sendMessage"))
	b.dispatch(ctx, startInvite(tOwner, code))
	for _, c := range e.m.callsOf("sendMessage")[n0:] {
		if strings.Contains(c.Form["text"], "уже есть доступ") {
			t.Fatal("лишнее сообщение «уже есть доступ»")
		}
	}
}
