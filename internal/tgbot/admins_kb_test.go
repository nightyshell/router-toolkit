package tgbot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAdminsKeyboardStaysAndSharedUserID(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	calls := e.m.all()
	kbID := int64(0)
	for _, c := range calls {
		if c.Method == "sendMessage" && strings.Contains(c.Form["reply_markup"], "request_users") {
			kbID = 1
		}
		if strings.Contains(c.Form["reply_markup"], "remove_keyboard") {
			t.Fatalf("клавиатура снята сразу после показа: %s %v", c.Method, c.Form)
		}
	}
	if kbID == 0 {
		t.Fatal("сообщение с клавиатурой request_users не отправлено")
	}
	// users_shared: у SharedUser ID лежит в поле user_id
	var u update
	raw := `{"message_id":9,"from":{"id":1001},"chat":{"id":1001},"users_shared":{"request_id":71,"users":[{"user_id":2002,"first_name":"Shared","username":"shared_fake"}]}}`
	if err := json.Unmarshal([]byte(raw), &u.Message); err != nil {
		t.Fatal(err)
	}
	b.dispatch(ctx, u)
	r, _ := e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Вы уверены") || !strings.Contains(r.Form["text"], "shared_fake") || strings.Contains(r.Form["text"], "Не удалось определить") {
		t.Fatalf("users_shared: %s", r.Form["text"])
	}
}
