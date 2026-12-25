package tgbot

import (
	"context"
	"strings"
	"testing"
)

func TestUpdateNoticeNoPileUpAndOK(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	acked := 0
	SetUpdateAckHook(func() { acked++ })
	defer SetUpdateAckHook(nil)

	ids, err := b.PostUpdateNotice(ctx, "🔄 первое", nil, 0, 0)
	if err != nil || ids[1] == 0 {
		t.Fatal(err, ids)
	}
	first := ids[1]
	sent := m.callsOf("sendMessage")
	if len(sent) != 1 || !strings.Contains(sent[0].Form["reply_markup"], "✅ ОК") || strings.Contains(sent[0].Form["reply_markup"], "Меню") {
		t.Fatalf("ожидалось одно сообщение с кнопкой ОК: %+v", sent)
	}
	// второе и третье обновление до «✅ ОК» — правится то же сообщение
	ids, _ = b.PostUpdateNotice(ctx, "🔄 второе", ids, 0, 0)
	ids, _ = b.PostUpdateNotice(ctx, "🔄 третье", ids, 0, 0)
	if ids[1] != first || len(m.callsOf("sendMessage")) != 1 {
		t.Fatal("уведомления накопились", ids, len(m.callsOf("sendMessage")))
	}
	if e := m.callsOf("editMessageText"); len(e) != 2 || !strings.Contains(e[1].Form["text"], "третье") {
		t.Fatal("прежнее уведомление не обновлено")
	}
	st := b.state(1)
	b.mu.Lock()
	nFeed, unread := 0, len(st.notes)
	for _, f := range st.feed {
		if f.key == updateNoticeKey {
			nFeed++
		}
	}
	b.mu.Unlock()
	if nFeed != 1 || unread != 1 {
		t.Fatal("история должна содержать одну непрочитанную запись", nFeed, unread)
	}

	// «✅ ОК»: сообщение удалено, запись прочитана и осталась в истории, показано главное меню
	b.dispatch(ctx, cb(1, first, updateOKData))
	del := m.callsOf("deleteMessage")
	if len(del) != 1 || del[0].Form["message_id"] != itoa(first) {
		t.Fatal("уведомление не удалено", del)
	}
	b.mu.Lock()
	_, stillUnread := st.notes[updateNoticeKey]
	inFeed := false
	for _, f := range st.feed {
		inFeed = inFeed || f.key == updateNoticeKey
	}
	b.mu.Unlock()
	if stillUnread || !inFeed || acked != 1 {
		t.Fatal("не отмечено прочитанным", stillUnread, inFeed, acked)
	}
	last := m.callsOf("sendMessage")
	if len(last) != 2 || b.panelOf(1) == 0 {
		t.Fatal("главное меню не показано")
	}
	b.noticeCenter(ctx, 1, b.panelOf(1), "")
	found := false
	for _, c := range append(m.callsOf("editMessageText"), m.callsOf("sendMessage")...) {
		if strings.Contains(c.Form["text"], "Уведомления") && strings.Contains(c.Form["text"], "третье") {
			found = true
		}
	}
	if !found {
		t.Fatal("уведомление об обновлении не видно в «🔔 Уведомления»")
	}

	// после «✅ ОК» следующее обновление — новое сообщение
	ids, _ = b.PostUpdateNotice(ctx, "🔄 четвёртое", nil, 0, 0)
	if ids[1] == first {
		t.Fatal(ids)
	}
}

func TestUpdateNoticeReusesProgressMessage(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	ids, err := b.PostUpdateNotice(ctx, "🔄 обновлено", map[int64]int64{1: 40}, 1, 77)
	if err != nil || ids[1] != 77 {
		t.Fatal(err, ids)
	}
	if len(m.callsOf("sendMessage")) != 0 {
		t.Fatal("не должно быть нового сообщения")
	}
	del := m.callsOf("deleteMessage")
	if len(del) != 1 || del[0].Form["message_id"] != "40" {
		t.Fatal("прежнее неподтверждённое уведомление должно быть удалено", del)
	}
}
