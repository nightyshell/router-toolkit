package tgbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
)

type dangerMod struct{ ran *atomic.Bool }

func (dangerMod) Name() string                           { return "t" }
func (dangerMod) Start(context.Context, *core.Env) error { return nil }
func (m dangerMod) Commands() []core.Command {
	return []core.Command{{Name: "boom", Help: "опасно", TG: true, Admin: true, Menu: "Т",
		Run: func(ctx context.Context, env *core.Env, a []string) error {
			m.ran.Store(true)
			fmt.Fprint(env.Out, "done")
			return nil
		}}}
}

// Фейковый Bot API: отдаёт заранее заданные апдейты, записывает sendMessage.
func TestAllowlistAndConfirm(t *testing.T) {
	var ran atomic.Bool
	core.Register(dangerMod{&ran})
	var mu sync.Mutex
	var sent []string
	queue := [][]map[string]any{
		{ // чужой пользователь и владелец вызывают опасную команду
			{"update_id": 1, "message": map[string]any{"message_id": 1, "from": map[string]any{"id": 999}, "chat": map[string]any{"id": 999}, "text": "/t_boom"}},
			{"update_id": 2, "message": map[string]any{"message_id": 2, "from": map[string]any{"id": 123456789}, "chat": map[string]any{"id": 123456789}, "text": "/t_boom"}},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			var ups []map[string]any
			if len(queue) > 0 {
				ups, queue = queue[0], queue[1:]
			}
			mu.Unlock()
			if ups == nil {
				time.Sleep(50 * time.Millisecond)
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": ups})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			mu.Lock()
			sent = append(sent, r.Form.Get("chat_id")+"|"+r.Form.Get("text")+"|"+r.Form.Get("reply_markup"))
			// нажимаем кнопку подтверждения (первую) в ответ на вопрос
			if strings.Contains(r.Form.Get("reply_markup"), "a:") {
				var kb struct {
					InlineKeyboard [][]struct {
						CallbackData string `json:"callback_data"`
					} `json:"inline_keyboard"`
				}
				json.Unmarshal([]byte(r.Form.Get("reply_markup")), &kb)
				queue = append(queue, []map[string]any{{"update_id": 3, "callback_query": map[string]any{
					"id": "q", "from": map[string]any{"id": 123456789}, "data": kb.InlineKeyboard[0][0].CallbackData,
					"message": map[string]any{"message_id": 5, "chat": map[string]any{"id": 123456789}}}}})
			}
			mu.Unlock()
			w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()
	cfg, _ := config.Load("/nonexistent")
	b := &Bot{Token: "T", Allowed: map[int64]bool{123456789: true}, APIBase: srv.URL, Env: &core.Env{Cfg: cfg}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go b.Run(ctx)
	for ctx.Err() == nil && !ran.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if !ran.Load() {
		t.Fatalf("команда не выполнена после подтверждения; sent=%v", sent)
	}
	for _, s := range sent {
		if strings.HasPrefix(s, "999|") && !strings.Contains(s, "Запрос отправлен владельцу") {
			t.Fatalf("бот ответил пользователю не из белого списка: %s", s)
		}
	}
}

func TestStatusReadyAndTokenScrub(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	polled := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			polled++
			n := polled
			mu.Unlock()
			if n == 1 {
				w.Write([]byte(`{"ok":true,"result":[` +
					`{"update_id":1,"message":{"message_id":1,"from":{"id":123456789},"chat":{"id":123456789},"text":"/status"}},` +
					`{"update_id":2,"message":{"message_id":2,"from":{"id":999},"chat":{"id":999},"text":"/status"}}]}`))
				return
			}
			time.Sleep(50 * time.Millisecond)
			w.Write([]byte(`{"ok":true,"result":[]}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			mu.Lock()
			sent = append(sent, r.Form.Get("chat_id")+"|"+r.Form.Get("text"))
			mu.Unlock()
			w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()
	cfg, _ := config.Load("/nonexistent")
	ready := make(chan string, 2)
	b := &Bot{Token: "111:SECRETSECRETSECRETSECRETSECRET", Allowed: map[int64]bool{123456789: true}, APIBase: srv.URL,
		Env: &core.Env{Cfg: cfg}, Status: func(context.Context) string { return "STATUS-OK" },
		OnReady: func(r string) { ready <- r }}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go b.Run(ctx)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("OnReady не вызван")
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	okOwner, okStranger := false, false
	for _, s := range sent {
		if s == "123456789|STATUS-OK" {
			okOwner = true
		}
		if strings.HasPrefix(s, "999|") && !strings.Contains(s, "Запрос отправлен владельцу") {
			okStranger = true
		}
	}
	if !okOwner || okStranger {
		t.Fatalf("owner=%v stranger=%v sent=%v", okOwner, okStranger, sent)
	}

	// ошибка сети не должна содержать токен
	b2 := &Bot{Token: "111:SECRETSECRETSECRETSECRETSECRET", APIBase: "http://127.0.0.1:1", hc: &http.Client{Timeout: time.Second}}
	err := b2.api(context.Background(), "getMe", nil, nil)
	if err == nil || strings.Contains(err.Error(), "SECRETSECRET") {
		t.Fatalf("токен в ошибке: %v", err)
	}
}
