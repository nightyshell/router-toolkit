package tgbot

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func inviteFromScreen(t *testing.T, e *admEnv) (string, string) {
	t.Helper()
	var last call
	for _, c := range append(e.m.callsOf("editMessageText"), e.m.callsOf("sendMessage")...) {
		if strings.Contains(c.Form["text"], "Приглашение создано") {
			last = c
		}
	}
	if last.Method == "" {
		t.Fatal("нет экрана приглашения")
	}
	_, code, _ := strings.Cut(last.Form["text"], "?start=adm_")
	code = strings.Fields(code)[0]
	return code, last.Form["reply_markup"]
}

func startInvite(id int64, code string) update {
	u := msgFrom(id, id, "/start adm_"+code)
	u.Message.From.FirstName = "Гость"
	u.Message.From.Username = "fake_guest"
	return u
}

func ownerGot(e *admEnv, sub string) bool {
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "1001" && strings.Contains(c.Form["text"], sub) {
			return true
		}
	}
	return false
}

func TestAdminsInviteFlow(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	b.Username = "fake_router_bot"
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:aiv:"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:2m"))
	code, mk := inviteFromScreen(t, e)
	if len(code) < 16 {
		t.Fatalf("короткий код %q", code)
	}
	link := "https://t.me/fake_router_bot?start=adm_" + code
	want := "https://t.me/share/url?url=" + url.QueryEscape(link) + "&text=" + url.QueryEscape(inviteShare)
	mk = strings.ReplaceAll(mk, `\u0026`, "&")
	if !strings.Contains(mk, want) || !strings.Contains(mk, "Отправить приглашение") || !strings.Contains(mk, "Отменить приглашение") {
		t.Fatalf("кнопки: %s", mk)
	}
	raw, _ := os.ReadFile(e.path)
	if !strings.Contains(string(raw), code) {
		t.Fatal("приглашение не сохранено")
	}

	// использование
	b.dispatch(ctx, startInvite(tAdm, code))
	if !ownerGot(e, "Вы уверены, что хотите добавить этого человека администратором?") || !ownerGot(e, "@fake_guest") || !ownerGot(e, "2 месяца") {
		t.Fatal("владелец не получил подтверждение")
	}
	got := false
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "2002" && strings.Contains(c.Form["text"], "ждём подтверждения владельца") {
			got = true
		}
	}
	if !got || b.allowed(tAdm) {
		t.Fatal("приглашённый: ответ или доступ до подтверждения")
	}
	// повторное использование
	b.dispatch(ctx, startInvite(tAdm2, code))
	if ownerGot(e, "ID: 2003") || b.allowed(tAdm2) {
		t.Fatal("ссылка сработала второй раз")
	}

	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:aik:"+code))
	if !b.AdmActive(tAdm) {
		t.Fatal("после «Да» администратор не добавлен")
	}
	l := e.saved(t)
	if len(l) != 1 || l[0].Until < tBase+50*24*3600 || l[0].Until > tBase+62*24*3600 {
		t.Fatalf("срок 2 месяца: %+v", l)
	}
}

func TestAdminsInviteRejectExpiryCancel(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	e.b.Username = "fake_router_bot"
	e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:0"))
	code, _ := inviteFromScreen(t, e)
	e.b.dispatch(ctx, startInvite(tAdm, code))
	e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ain:"+code))
	if e.b.allowed(tAdm) {
		t.Fatal("после «Нет» доступ выдан")
	}

	e = newAdmEnv(t, "")
	e.b.Username = "fake_router_bot"
	e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:0"))
	code, _ = inviteFromScreen(t, e)
	e.advance(25 * 3600)
	e.b.dispatch(ctx, startInvite(tAdm, code))
	if ownerGot(e, "Вы уверены") {
		t.Fatal("просроченное приглашение дошло до владельца")
	}
	polite := 0
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "2002" && strings.Contains(c.Form["text"], "недействительна") {
			polite++
		}
	}
	e.b.dispatch(ctx, startInvite(tAdm, code))
	n := 0
	for _, c := range e.m.callsOf("sendMessage") {
		if c.Form["chat_id"] == "2002" && strings.Contains(c.Form["text"], "недействительна") {
			n++
		}
	}
	if polite != 1 || n != 1 {
		t.Fatalf("вежливый ответ/ограничение частоты: %d %d", polite, n)
	}

	e = newAdmEnv(t, "")
	e.b.Username = "fake_router_bot"
	e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:0"))
	code, _ = inviteFromScreen(t, e)
	e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:aix:"+code))
	e.b.dispatch(ctx, startInvite(tAdm, code))
	if ownerGot(e, "Вы уверены") {
		t.Fatal("отменённое приглашение сработало")
	}

	// не владелец не может создать приглашение
	e = newAdmEnv(t, `{"list":[{"id":2002}]}`)
	e.b.Username = "fake_router_bot"
	e.b.LoadAdmins()
	e.b.dispatch(ctx, cbFrom(tAdm, tAdm, "w:ait:0"))
	e.b.amu.Lock()
	n = len(e.b.invites)
	e.b.amu.Unlock()
	if n != 0 {
		t.Fatal("администратор создал приглашение")
	}
	_ = time.Hour
}

func TestAdminsInviteLimit(t *testing.T) {
	ctx := context.Background()
	e := newAdmEnv(t, "")
	e.b.Username = "fake_router_bot"
	for i := 0; i < 6; i++ {
		e.b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ait:0"))
	}
	e.b.amu.Lock()
	n := len(e.b.invites)
	e.b.amu.Unlock()
	if n != 5 {
		t.Fatalf("приглашений %d, ожидалось 5", n)
	}
}
