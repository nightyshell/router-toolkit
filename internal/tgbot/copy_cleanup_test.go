package tgbot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyTextButtonJSONAndGuard(t *testing.T) {
	j, _ := json.Marshal(button{"📋 Скопировать команду", "copy:ssh -p 1 root@h"})
	if string(j) != `{"text":"📋 Скопировать команду","copy_text":{"text":"ssh -p 1 root@h"}}` {
		t.Fatal(string(j))
	}
	long := strings.Repeat("я", 257)
	if CopyTextSafe(long) != "" || CopyTextSafe("") != "" || CopyTextSafe(strings.Repeat("я", 256)) == "" ||
		CopyTextSafe(strings.Repeat("😀", 129)) != "" { // эмодзи — 2 единицы UTF-16
		t.Fatal("лимит 1–256")
	}
	rows := toRows([][][2]string{{{"c", "copy:" + long}}, {{"ok", "x:"}}})
	if len(rows) != 1 || rows[0][0].Data != "x:" {
		t.Fatalf("длинная copy-кнопка должна пропасть: %v", rows)
	}
}

func TestDebugShownInWindowNoNewMessages(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	acts := []string{}
	b.Hooks.DebugState = func() (bool, string) { return true, "" }
	b.Hooks.DebugAllowed = func(int64) bool { return true }
	b.Hooks.DebugAct = func(chat, msg int64, act string) {
		acts = append(acts, act)
		b.ShowRoute(ctx, chat, "debug", "🛠 <b>Доступ для отладки открыт</b>", true, [][][2]string{{{"📋 Скопировать команду", "copy:ssh x"}}})
	}
	b.liveMenu(ctx, 1, "")
	p := b.panelOf(1)
	b.onButton(ctx, 1, p, "w:xg:")
	e, _ := m.last("editMessageText")
	if len(acts) != 1 || e.Form["message_id"] != itoa(p) || !strings.Contains(e.Form["text"], "Доступ для отладки открыт") ||
		!strings.Contains(e.Form["reply_markup"], `"copy_text":{"text":"ssh x"}`) {
		t.Fatalf("экран отладки в окне: %v %v", acts, e.Form)
	}
	b.onButton(ctx, 1, p, "dr:")
	if m.count("sendMessage") != 1 || b.routeNow(1) != "debug" {
		t.Fatalf("отдельных сообщений нет: %d", m.count("sendMessage"))
	}
}

func TestStartupCleanupAndBareStart(t *testing.T) {
	m := newMock(t)
	m.fail = func(c call) string {
		if c.Method == "deleteMessage" && c.Form["message_id"] == "11" {
			return "Bad Request: message can't be deleted"
		}
		return ""
	}
	b := newTestBot(t, m)
	b.StatePath = filepath.Join(t.TempDir(), "st.json")
	b.markDetached(1, 0)
	st := b.state(1)
	st.olds, st.panel = []int64{11, 12}, 13
	b.saveState()

	b2 := newTestBot(t, m) // «перезапуск»
	b2.StatePath = b.StatePath
	b2.loadState()
	b2.initTelegram(context.Background())
	var del []string
	for _, c := range m.all() {
		if c.Method == "deleteMessage" {
			del = append(del, c.Form["message_id"])
		}
	}
	if strings.Join(del, ",") != "11,12" || b2.panelOf(1) != 13 || len(b2.state(1).olds) != 0 {
		t.Fatalf("при старте: удалены %v, окно %d", del, b2.panelOf(1))
	}
	b2.state(1).olds = []int64{20}
	b2.onText(context.Background(), 1, 30, "/start")
	del = nil
	for _, c := range m.all() {
		if c.Method == "deleteMessage" {
			del = append(del, c.Form["message_id"])
		}
	}
	got := strings.Join(del, ",")
	if !strings.HasSuffix(got, "30,20,13") || b2.panelOf(1) == 13 {
		t.Fatalf("/start: удалены %s, окно %d", got, b2.panelOf(1))
	}
}
