package tgbot

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

var counterRe = regexp.MustCompile(`"text":"(\d+)/(\d+)"`)

func lastShown(m *mockTG) (call, bool) {
	var best call
	found := false
	for _, c := range m.all() {
		if (c.Method == "editMessageText" || c.Method == "sendMessage") && strings.Contains(c.Form["reply_markup"], "noop:") {
			best, found = c, true
		}
	}
	return best, found
}

func pageCounter(t *testing.T, m *mockTG) (int, int) {
	t.Helper()
	c, ok := lastShown(m)
	if !ok {
		t.Fatal("нет сообщения")
	}
	mm := counterRe.FindStringSubmatch(c.Form["reply_markup"])
	if mm == nil {
		t.Fatalf("нет счётчика: %s", c.Form["reply_markup"])
	}
	var a, b int
	fmt.Sscanf(mm[1]+" "+mm[2], "%d %d", &a, &b)
	return a, b
}

func navLabels(m *mockTG) string {
	c, _ := lastShown(m)
	var out []string
	for _, bt := range buttonsOf(c) {
		switch bt.Text {
		case "⏮", "◀", "▶", "⏭":
			out = append(out, bt.Text)
		}
	}
	return strings.Join(out, " ")
}

func TestPagerStartsAtEndAndJumps(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&sb, "строка журнала установки %d\n", i)
	}
	b.showResult(ctx, 1, 0, sb.String(), "")
	cur, n := pageCounter(t, m)
	if n < 3 || cur != n {
		t.Fatalf("должно открыться на последней странице: %d/%d", cur, n)
	}
	if l := navLabels(m); l != "⏮ ◀" {
		t.Fatalf("на последней странице: %q", l)
	}
	// граница: вперёд/в конец с последней страницы — без паники, страница та же
	b.showPage(ctx, 1, b.panelOf(1), n)
	b.showPage(ctx, 1, b.panelOf(1), n+5)
	if cur, _ = pageCounter(t, m); cur != n {
		t.Fatal(cur)
	}
	p := b.panelOf(1)
	b.dispatch(ctx, cb(1, p, "pg:0")) // ⏮
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatalf("⏮: %d", cur)
	}
	if l := navLabels(m); l != "▶ ⏭" {
		t.Fatalf("на первой странице: %q", l)
	}
	b.dispatch(ctx, cb(1, p, "pg:-1")) // граница назад
	b.showPage(ctx, 1, p, -3)
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatal(cur)
	}
	b.dispatch(ctx, cb(1, p, "pg:1")) // ▶
	if cur, _ = pageCounter(t, m); cur != 2 {
		t.Fatalf("▶: %d", cur)
	}
	if l := navLabels(m); l != "⏮ ◀ ▶ ⏭" {
		t.Fatalf("в середине: %q", l)
	}
	b.dispatch(ctx, cb(1, p, "pg:0")) // ◀
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatalf("◀: %d", cur)
	}
	b.dispatch(ctx, cb(1, p, fmt.Sprintf("pg:%d", n-1))) // ⏭
	if cur, _ = pageCounter(t, m); cur != n {
		t.Fatalf("⏭: %d", cur)
	}
	// справка открывается с первой страницы
	b.showResultO(ctx, 1, p, sb.String(), "", resOpt{First: true})
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatalf("справка: %d", cur)
	}
}
