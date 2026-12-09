package tgbot

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestURLButtonMarkup(t *testing.T) {
	m := markup([][]button{{{"Регистрация", "url:https://cloudpub.ru/auth/sign-up"}, {"Назад", "home:"}}})
	if !strings.Contains(m, `"url":"https://cloudpub.ru/auth/sign-up"`) || strings.Contains(m, `"callback_data":"url:`) ||
		!strings.Contains(m, `"callback_data":"home:"`) {
		t.Fatal(m)
	}
}

func TestCloudPubConnectFlow(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	var mu sync.Mutex
	saved, got := "", ""
	b.Hooks.CloudPub = func() (bool, string) {
		mu.Lock()
		defer mu.Unlock()
		return saved != "", "токен ••••" + saved[max(0, len(saved)-4):]
	}
	b.Hooks.CloudPubConnect = func(_ context.Context, s string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		got = s
		if s != "good-token-1234" {
			return "", errors.New("CloudPub не принял токен")
		}
		saved = s
		return "токен ••••1234", nil
	}
	b.Hooks.CloudPubOff = func() error { mu.Lock(); saved = ""; mu.Unlock(); return nil }

	// раздел показывает кнопку подключения
	b.dispatch(ctx, cb(10, 101, "m:🔓 Удалённый доступ"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "Подключить CloudPub (работает из России)") {
		t.Fatalf("нет кнопки CloudPub: %s", c.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "w:cp:"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "токен") || !strings.Contains(c.Form["reply_markup"], `"url":"https://cloudpub.ru/auth/sign-up"`) {
		t.Fatalf("инструкция: %v", c.Form)
	}
	// неверный токен: сообщение удалено, ошибка, ждём снова
	b.dispatch(ctx, txtID(10, 70, "bad-token-0000"))
	waitIdle(b, 10)
	if !deleted(m, "70") {
		t.Fatal("сообщение с токеном не удалено")
	}
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "не принял") || b.state(10).await != "cpk:" {
		t.Fatalf("ошибка токена: %v await=%q", c.Form["text"], b.state(10).await)
	}
	if strings.Contains(c.Form["text"], "bad-token-0000") {
		t.Fatal("токен попал в сообщение")
	}
	// верный токен
	b.dispatch(ctx, txtID(10, 71, " good-token-1234 "))
	waitIdle(b, 10)
	if !deleted(m, "71") || strings.TrimSpace(got) != "good-token-1234" {
		t.Fatalf("удаление/передача токена: %q", got)
	}
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "CloudPub подключён") || strings.Contains(c.Form["text"], "good-token-1234") {
		t.Fatalf("подтверждение: %s", c.Form["text"])
	}
	// экран подключённого: заменить/отключить
	b.dispatch(ctx, cb(10, 101, "w:cp:"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:cpr:") || !strings.Contains(c.Form["reply_markup"], "w:cpd:") {
		t.Fatalf("кнопки управления: %s", c.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "w:cpd:"))
	b.dispatch(ctx, cb(10, 101, "w:cpy:"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "отключён") || saved != "" {
		t.Fatalf("отключение: %s", c.Form["text"])
	}
}

func deleted(m *mockTG, id string) bool {
	for _, d := range m.callsOf("deleteMessage") {
		if d.Form["message_id"] == id {
			return true
		}
	}
	return false
}
