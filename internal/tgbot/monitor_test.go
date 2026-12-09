package tgbot

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

func TestStatusMonitors(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	var mu sync.Mutex
	var calls []string
	b.Hooks.Monitor = func(ctx context.Context, page, mode string, limit int) (string, bool, error) {
		mu.Lock()
		calls = append(calls, page+":"+mode+":"+itoa(int64(limit)))
		mu.Unlock()
		return "<b>card " + page + "</b>", page != "sys", nil
	}
	wait := func(want string) call {
		var c call
		for i := 0; i < 200; i++ {
			c, _ = m.last("editMessageText")
			if strings.Contains(c.Form["text"], want) {
				return c
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("нет %q: %v", want, c.Form)
		return c
	}
	// блок «Статус» — три монитора
	b.dispatch(ctx, cb(10, 101, "m:"+menu.Status))
	c, _ := m.last("editMessageText")
	for _, s := range []string{menu.SysMon, menu.TrafMon, menu.WifiMon} {
		if !strings.Contains(c.Form["reply_markup"], "m:"+s) {
			t.Fatalf("нет %s: %s", s, c.Form["reply_markup"])
		}
	}
	// системный монитор
	b.dispatch(ctx, cb(10, 101, "m:"+menu.SysMon))
	c = wait("card sys")
	for _, w := range []string{"🔄 Обновить", "status:", "m:" + menu.Status, "🏠 Меню"} {
		if !strings.Contains(c.Form["reply_markup"], w) {
			t.Fatalf("sys: нет %q: %s", w, c.Form["reply_markup"])
		}
	}
	if c.Form["parse_mode"] != "HTML" {
		t.Fatal("не HTML")
	}
	// трафик: режимы и «Показать ещё»
	waitIdle(b, 10)
	b.dispatch(ctx, cb(10, 101, "m:"+menu.TrafMon))
	c = wait("card traf")
	rm := c.Form["reply_markup"]
	if !strings.Contains(rm, "w:mon:traf:v:5") || !strings.Contains(rm, "✅ ⚡ По скорости") || !strings.Contains(rm, "w:mon:traf:s:15") {
		t.Fatalf("traf: %s", rm)
	}
	waitIdle(b, 10)
	b.dispatch(ctx, cb(10, 101, "w:mon:traf:v:15"))
	waitIdle(b, 10)
	b.dispatch(ctx, cb(10, 101, "w:mon:wifi::999"))
	wait("card wifi")
	waitIdle(b, 10)
	mu.Lock()
	got := strings.Join(calls, ",")
	mu.Unlock()
	for _, w := range []string{"sys::0", "traf:s:5", "traf:v:15", "wifi::60"} {
		if !strings.Contains(got, w) {
			t.Fatalf("вызовы: %s (нет %s)", got, w)
		}
	}
	// старая кнопка «Сохранить настройки» безвредна
	b.dispatch(ctx, cb(10, 101, "c:router_save"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "больше нет") {
		t.Fatal(c.Form["text"])
	}
}
