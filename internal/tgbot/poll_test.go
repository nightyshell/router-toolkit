package tgbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/netx"
)

func fastPoll(t *testing.T) {
	a, b, c, d := pollMin.get(), pollMax.get(), pickMax.get(), iterMax.get()
	pollMin.set(10 * time.Millisecond)
	pollMax.set(40 * time.Millisecond)
	t.Cleanup(func() { pollMin.set(a); pollMax.set(b); pickMax.set(c); iterMax.set(d) })
}

// getUpdates падает много раз подряд (Telegram недоступен), потом оживает: цикл обязан дожить и принять обновление.
func TestRunSurvivesLongOutage(t *testing.T) {
	fastPoll(t)
	var calls atomic.Int32
	got := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !contains(r.URL.Path, "getUpdates") {
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{}})
			return
		}
		n := calls.Add(1)
		if n < 8 {
			http.Error(w, "boom", 502) // не JSON и не ok
			return
		}
		select {
		case got <- struct{}{}:
		default:
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
	}))
	defer srv.Close()
	b := &Bot{Token: "T", Allowed: map[int64]bool{1: true}, APIBase: srv.URL}
	runBot(t, b)
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatalf("цикл опроса не пережил %d ошибок подряд", calls.Load())
	}
}

// runBot запускает цикл и по окончании теста останавливает и дожидается его (до восстановления пределов).
func runBot(t *testing.T, b *Bot) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); b.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func contains(s, sub string) bool { return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0) }
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// Итерация зависла (выбор маршрута не возвращается и не слушает ctx) — цикл не должен молчать вечно.
func TestRunAbandonsHungIteration(t *testing.T) {
	fastPoll(t)
	iterMax.set(150 * time.Millisecond)
	var picks atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release); time.Sleep(300 * time.Millisecond) })
	b := &Bot{Token: "T", Allowed: map[int64]bool{1: true}}
	b.RoutesFn = func(ctx context.Context) []netx.Route {
		picks.Add(1)
		<-release // игнорирует ctx
		return nil
	}
	runBot(t, b)
	deadline := time.After(5 * time.Second)
	for picks.Load() < 3 {
		select {
		case <-deadline:
			t.Fatalf("зависшие итерации не бросаются: попыток выбора маршрута %d", picks.Load())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Паника в обработчике обновления не роняет цикл и освобождает чат.
func TestDispatchPanicRecovered(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks.Monitor = func(ctx context.Context, page, mode string, limit int) (string, bool, error) {
		var mm map[string]int
		mm["x"] = 1 // паника
		return "", false, nil
	}
	b.dispatchGuarded(context.Background(), cb(1, 5, "m:📶 Монитор Wi-Fi"))
	waitIdle(b, 1)
	// бот жив: следующее обновление обрабатывается
	b.dispatchGuarded(context.Background(), txt(1, "/menu"))
}
