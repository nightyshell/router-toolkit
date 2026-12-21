package tgbot

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

func storageBot(t *testing.T, m *mockTG, owner bool, acts *[]string) *Bot {
	b := newTestBot(t, m)
	b.Hooks.DebugAllowed = func(int64) bool { return owner }
	b.Hooks.StorageView = func(_ context.Context, path string) (string, [][][2]string) {
		return menu.Breadcrumb(menu.Storage) + "\n\nэкран[" + path + "]", [][][2]string{{{"⏏️ Отключить", "sa:um:sdb1"}}}
	}
	b.Hooks.StorageAct = func(_ context.Context, act string, out io.Writer, prog func(ActProgress)) (string, error) {
		prog(ActProgress{Title: "t", Stage: "x"})
		*acts = append(*acts, act)
		io.WriteString(out, "⏏️ sdb1 отключён <ok>")
		if act == "um:sdc1" {
			return "", errors.New("раздел sdc1 не найден")
		}
		return "p:sdb1", nil
	}
	return b
}

func waitText(t *testing.T, m *mockTG, want string) string {
	for i := 0; i < 200; i++ {
		if e, ok := m.last("editMessageText"); ok && strings.Contains(e.Form["text"], want) {
			return e.Form["text"]
		}
		time.Sleep(10 * time.Millisecond)
	}
	e, _ := m.last("editMessageText")
	t.Fatalf("нет %q: %q", want, e.Form["text"])
	return ""
}

func TestStorageSectionInWindow(t *testing.T) {
	m := newMock(t)
	var acts []string
	b := storageBot(t, m, true, &acts)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	p := b.panelOf(1)
	sends := m.count("sendMessage")
	b.onButton(ctx, 1, p, "m:"+menu.Storage)
	txt := waitText(t, m, "экран[]")
	if e, _ := m.last("editMessageText"); e.Form["parse_mode"] != "HTML" || !strings.Contains(txt, "<b>💾 Накопители и USB</b>") {
		t.Fatalf("обзор: %q", txt)
	}
	b.onButton(ctx, 1, p, "sv:d:sdb")
	waitText(t, m, "экран[d:sdb]")
	if b.state(1).route != "sv:d:sdb" {
		t.Fatalf("route %q", b.state(1).route)
	}
	b.onButton(ctx, 1, p, "sa:um:sdb1")
	txt = waitText(t, m, "экран[p:sdb1]")
	if !strings.Contains(txt, "✅ Готово.") || !strings.Contains(txt, "<blockquote expandable>⏏️ sdb1 отключён &lt;ok&gt;</blockquote>") ||
		len(acts) != 1 || acts[0] != "um:sdb1" {
		t.Fatalf("результат: %q %v", txt, acts)
	}
	b.onButton(ctx, 1, p, "sa:um:sdc1")
	if txt = waitText(t, m, "❌ раздел sdc1 не найден"); !strings.Contains(txt, "экран[]") {
		t.Fatalf("ошибка → обзор: %q", txt)
	}
	if m.count("sendMessage") != sends {
		t.Fatal("всё — в одном окне, без новых сообщений")
	}
}

func TestStorageActOwnerOnly(t *testing.T) {
	m := newMock(t)
	var acts []string
	b := storageBot(t, m, false, &acts)
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	b.onButton(ctx, 1, b.panelOf(1), "sa:um:sdb1")
	waitText(t, m, "только владелец")
	if len(acts) != 0 {
		t.Fatal("не владелец не выполняет действия")
	}
}
