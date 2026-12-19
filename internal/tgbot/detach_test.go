package tgbot

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
)

// Регрессия v0.1.23: dispatchGuarded отменяет контекст обработчика при возврате, а фоновая горутина
// async дописывала итоговый экран через этот контекст → «context canceled», экран «📊 Статус» не приходил.
func TestAsyncResultSurvivesHandlerReturn(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		got = append(got, r.Form.Get("text"))
		mu.Unlock()
		w.Write([]byte(`{"ok":true,"result":{"message_id":5}}`))
	}))
	defer srv.Close()
	cfg, _ := config.Load("/nonexistent")
	b := &Bot{Token: "1:x", APIBase: srv.URL, hc: srv.Client(), Env: &core.Env{Cfg: cfg}}
	ctx, cancel := context.WithCancel(context.Background())
	b.async(ctx, 42, 5, "", func(context.Context, *bytes.Buffer) (string, [][]button, bool, error) {
		time.Sleep(100 * time.Millisecond)
		return "RESULT-SCREEN", nil, false, nil
	})
	cancel() // обработчик вернулся — dispatchGuarded отменил его контекст
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := strings.Contains(strings.Join(got, "\n"), "RESULT-SCREEN")
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("итоговый экран не отправлен после отмены контекста обработчика: %q", got)
}
