package tgbot

import (
	"context"
	"strings"
	"testing"
)

// Карточка контакта: итог — только экран подтверждения; подсказка с клавиатурой удаляется, новых сообщений нет.
func TestAdminsContactOneMessage(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	hintID := ""
	for _, c := range e.m.all() {
		if c.Method == "sendMessage" && strings.Contains(c.Form["reply_markup"], "request_users") {
			hintID = "sent"
		}
	}
	if hintID == "" {
		t.Fatal("подсказка с клавиатурой не отправлена")
	}
	before := len(e.m.all())
	c := msgFrom(tOwner, tOwner, "")
	c.Message.Contact = &struct {
		PhoneNumber string `json:"phone_number"`
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		UserID      int64  `json:"user_id"`
	}{FirstName: "Card", UserID: tAdm}
	b.dispatch(ctx, c)
	visible, confirm, hintDeleted := 0, 0, false
	for _, s := range e.m.all()[before:] {
		switch s.Method {
		case "sendMessage":
			if strings.Contains(s.Form["text"], "Нажмите кнопку") {
				t.Fatal("подсказка отправлена повторно")
			}
			if s.Form["text"] != "⌨️" {
				visible++
			}
		case "editMessageText":
			if strings.Contains(s.Form["text"], "Вы уверены") {
				confirm++
			}
		case "deleteMessage":
			if s.Form["message_id"] == "102" {
				hintDeleted = true
			}
		}
	}
	if visible != 0 || confirm != 1 || !hintDeleted {
		t.Fatalf("новых сообщений %d, подтверждений %d, подсказка удалена %v", visible, confirm, hintDeleted)
	}
	// завершение: «Выбрать другого» — подсказки не остаётся и она не отправляется снова
	before = len(e.m.all())
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	for _, s := range e.m.all()[before:] {
		if s.Method == "sendMessage" {
			t.Fatalf("лишнее сообщение после «выбрать другого»: %q", s.Form["text"])
		}
	}
}
