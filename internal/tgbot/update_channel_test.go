package tgbot

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUpdateChannelSwitch(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	b.Hooks.DebugAllowed = func(chat int64) bool { return chat == 10 }
	var mu sync.Mutex
	ch := "main"
	ran := ""
	b.Hooks.UpdateChannel = func() string { mu.Lock(); defer mu.Unlock(); return ch }
	b.Hooks.SetUpdateChannel = func(v string) error { mu.Lock(); ch = v; mu.Unlock(); return nil }
	b.Hooks.UpdateCheck = func(context.Context) (UpdateInfo, error) {
		c := b.Hooks.UpdateChannel()
		if c == "dev" {
			return UpdateInfo{Current: "v0.1.24", Latest: "v0.1.25-dev", Newer: true, Channel: c}, nil
		}
		return UpdateInfo{Current: "v0.1.24", Latest: "v0.1.24", Channel: c}, nil
	}
	b.Hooks.UpdateRun = func(_ context.Context, tag string, _ io.Writer) error {
		mu.Lock()
		ran = tag
		mu.Unlock()
		return nil
	}
	wait := func(want string) call {
		t.Helper()
		var c call
		for i := 0; i < 200; i++ {
			c, _ = m.last("editMessageText")
			if strings.Contains(c.Form["text"], want) && !strings.Contains(c.Form["text"], "Проверяю новую версию") {
				return c
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("нет %q: %v", want, c.Form)
		return c
	}

	b.dispatch(ctx, cb(20, 201, "w:suc:dev"))
	if b.Hooks.UpdateChannel() != "main" {
		t.Fatal("не владелец сменил канал")
	}

	b.dispatch(ctx, cb(10, 101, "w:su:"))
	c := wait("Канал обновлений: main")
	if !strings.Contains(c.Form["reply_markup"], "w:suc:dev") || !strings.Contains(c.Form["text"], "main — стабильные версии, dev — тестовые сборки") {
		t.Fatalf("экран main: %v", c.Form)
	}

	b.dispatch(ctx, cb(10, 101, "w:suc:dev"))
	c = wait("Доступна: v0.1.25-dev")
	if !strings.Contains(c.Form["text"], "Канал обновлений: dev") || !strings.Contains(c.Form["reply_markup"], "w:suc:main") ||
		!strings.Contains(c.Form["reply_markup"], "w:suy:v0.1.25-dev@dev") {
		t.Fatalf("экран dev: %v", c.Form)
	}

	b.dispatch(ctx, cb(10, 101, "w:suc:main"))
	wait("Канал обновлений: main")

	// Старая кнопка установки из другого канала ничего не устанавливает.
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.25-dev@dev"))
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	got := ran
	mu.Unlock()
	if got != "" {
		t.Fatalf("установлено из другого канала: %s", got)
	}

	b.dispatch(ctx, cb(10, 101, "w:suc:dev"))
	wait("Доступна: v0.1.25-dev")
	b.dispatch(ctx, cb(10, 101, "w:suy:v0.1.25-dev@dev"))
	wait("перезапускается")
	mu.Lock()
	got = ran
	mu.Unlock()
	if got != "v0.1.25-dev" {
		t.Fatalf("ran=%q", got)
	}
}
