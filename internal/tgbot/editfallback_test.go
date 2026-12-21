package tgbot

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type failEdits struct{ rt http.RoundTripper }

func (f failEdits) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/editMessageText") {
		return nil, errors.New("dial tcp 149.154.166.110:443: i/o timeout")
	}
	return f.rt.RoundTrip(r)
}

// Сетевая ошибка правки — не повод слать новое окно (дубли «Накопители и USB»); отказ Telegram «не найдено» — повод.
func TestEditFallbackOnlyWhenMessageGone(t *testing.T) {
	if editGone(errors.New("dial tcp: i/o timeout")) || !editGone(&apiError{"Bad Request: message to edit not found"}) ||
		!editGone(&apiError{"Bad Request: message can't be edited"}) || editGone(&apiError{"Too Many Requests: retry after 5"}) {
		t.Fatal("editGone")
	}
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	panel := b.panelOf(1)
	sends := m.count("sendMessage")
	hc := b.httpc()
	tr := hc.Transport
	if tr == nil {
		tr = http.DefaultTransport
	}
	b.setHC(&http.Client{Transport: failEdits{tr}})
	if id := b.show(ctx, 1, panel, "экран", nil); id != panel {
		t.Fatalf("окно сменилось: %d → %d", panel, id)
	}
	if m.count("sendMessage") != sends || b.panelOf(1) != panel {
		t.Fatal("при сетевой ошибке ушло новое сообщение")
	}
	b.setHC(hc)
	m.mu.Lock()
	m.fail = func(c call) string {
		if c.Method == "editMessageText" {
			return "Bad Request: message to edit not found"
		}
		return ""
	}
	m.mu.Unlock()
	if id := b.show(ctx, 1, panel, "экран 2", nil); id == panel || m.count("sendMessage") != sends+1 {
		t.Fatal("сообщение удалено — должно прийти новое окно")
	}
}
