package tgbot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestDebugAccessFlow(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	b.state(20).kbGone = true
	var mu sync.Mutex
	var keys []DebugKey
	open, hoursGot := false, -1
	var acts []string
	b.Hooks.DebugAllowed = func(chat int64) bool { return chat == 10 }
	b.Hooks.DebugKeys = func() []DebugKey { mu.Lock(); defer mu.Unlock(); return append([]DebugKey(nil), keys...) }
	b.Hooks.DebugKeyAdd = func(line string) (DebugKey, error) {
		if !strings.HasPrefix(strings.TrimSpace(line), "ssh-ed25519 ") {
			return DebugKey{}, errors.New("это не публичный ключ SSH")
		}
		k := DebugKey{Type: "ssh-ed25519", Fingerprint: "SHA256:abc", Comment: "agent"}
		mu.Lock()
		keys = append(keys, k)
		mu.Unlock()
		return k, nil
	}
	b.Hooks.DebugKeyDel = func(fp string) error { mu.Lock(); keys = nil; mu.Unlock(); return nil }
	b.Hooks.DebugState = func() (bool, string) { return open, "" }
	b.Hooks.DebugOpen = func(chat, msg int64, hours int) error { open, hoursGot = true, hours; return nil }
	b.Hooks.DebugAct = func(chat, msg int64, act string) { acts = append(acts, act) }

	b.dispatch(ctx, cb(10, 101, "m:👤 Пользователи и доступ"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "Доступ для отладки") || !strings.Contains(c.Form["reply_markup"], "w:xk:") {
		t.Fatalf("нет кнопок отладки: %s", c.Form["reply_markup"])
	}
	// чужой чат не может управлять
	b.dispatch(ctx, cb(20, 201, "w:xgo:1"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "только владелец") || open {
		t.Fatalf("чужой чат: %v", c.Form["text"])
	}
	// без ключей — предложение добавить
	b.dispatch(ctx, cb(10, 101, "w:xg:"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:xka:") {
		t.Fatalf("без ключей: %v", c.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:xka:"))
	b.dispatch(ctx, txtID(10, 70, "-----BEGIN OPENSSH PRIVATE KEY-----"))
	waitIdle(b, 10)
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "не публичный") || b.state(10).await != "dgk:" {
		t.Fatalf("плохой ключ: %v", c.Form["text"])
	}
	b.dispatch(ctx, txtID(10, 71, "ssh-ed25519 AAAA agent"))
	waitIdle(b, 10)
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "Ключ добавлен") || !strings.Contains(c.Form["text"], "SHA256:abc") {
		t.Fatalf("добавление: %v", c.Form["text"])
	}
	// выбор срока и открытие
	b.dispatch(ctx, cb(10, 101, "w:xg:"))
	c, _ = m.last("editMessageText")
	for _, w := range []string{"w:xgo:1", "w:xgo:3", "w:xgo:0"} {
		if !strings.Contains(c.Form["reply_markup"], w) {
			t.Fatalf("нет %s: %s", w, c.Form["reply_markup"])
		}
	}
	b.dispatch(ctx, cb(10, 101, "w:xgo:3"))
	if !open || hoursGot != 3 {
		t.Fatalf("open=%v hours=%d", open, hoursGot)
	}
	// кнопки под сообщением сессии
	b.dispatch(ctx, cb(10, 300, "dx:"))
	b.dispatch(ctx, cb(10, 300, "dc:"))
	b.dispatch(ctx, cb(20, 300, "dc:"))
	if strings.Join(acts, ",") != "extend,close" {
		t.Fatalf("действия: %v", acts)
	}
	// удаление ключа
	b.dispatch(ctx, cb(10, 101, "w:xkd:0"))
	if len(b.Hooks.DebugKeys()) != 0 {
		t.Fatal("ключ не удалён")
	}
}
