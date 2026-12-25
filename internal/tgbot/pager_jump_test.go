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

func TestPagerStartsAtFirstAndJumps(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&sb, "строка журнала установки %d\n", i)
	}
	b.showResult(ctx, 1, 0, sb.String(), "")
	cur, n := pageCounter(t, m)
	if n < 3 || cur != 1 {
		t.Fatalf("обычный длинный вывод (список процессов и т.п.) открывается с первой страницы: %d/%d", cur, n)
	}
	if l := navLabels(m); l != "▶ ⏭" {
		t.Fatalf("на первой странице: %q", l)
	}
	// граница: вперёд/в конец с последней страницы — без паники, страница та же
	b.showPage(ctx, 1, b.panelOf(1), n-1)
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
	b.showResultO(ctx, 1, p, sb.String(), "", resOpt{})
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatalf("справка: %d", cur)
	}
}

// Журнал (resOpt.End) открывается с последней страницы; ⏮/⏭ работают и там.
func TestLogOutputOpensAtEnd(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&sb, "строка журнала %d\n", i)
	}
	b.showResultO(ctx, 1, 0, sb.String(), "", resOpt{End: true})
	cur, n := pageCounter(t, m)
	if n < 3 || cur != n {
		t.Fatalf("журнал: %d/%d", cur, n)
	}
	if l := navLabels(m); l != "⏮ ◀" {
		t.Fatalf("журнал на последней странице: %q", l)
	}
	p := b.panelOf(1)
	b.dispatch(ctx, cb(1, p, "pg:0"))
	if cur, _ = pageCounter(t, m); cur != 1 {
		t.Fatalf("журнал ⏮: %d", cur)
	}
	b.dispatch(ctx, cb(1, p, fmt.Sprintf("pg:%d", n-1)))
	if cur, _ = pageCounter(t, m); cur != n {
		t.Fatalf("журнал ⏭: %d", cur)
	}
	b.showPage(ctx, 1, p, n+3)
	if cur, _ = pageCounter(t, m); cur != n {
		t.Fatal(cur)
	}
}

// Команда, пометившая вывод журналом (env.SetLog), открывается с конца; обычная команда — с начала.
func TestLogFlagOpensAtEnd(t *testing.T) {
	registerFake()
	for _, tc := range []struct {
		cmd     string
		wantEnd bool
	}{{"c:router_log", true}, {"c:router_processes", false}, {"c:router_clients", false}, {"c:router_components", false}} {
		m := newMock(t)
		b := newTestBot(t, m)
		b.dispatch(context.Background(), cb(10, 101, tc.cmd))
		waitIdle(b, 10)
		cur, n := pageCounter(t, m)
		if n < 2 || (tc.wantEnd && cur != n) || (!tc.wantEnd && cur != 1) {
			t.Fatalf("%s: открыто %d/%d", tc.cmd, cur, n)
		}
		want := "▶ ⏭"
		if tc.wantEnd {
			want = "⏮ ◀"
		}
		if l := navLabels(m); l != want {
			t.Fatalf("%s: кнопки %q, ожидалось %q", tc.cmd, l, want)
		}
		// ⏮/⏭ работают и для списков, и для журналов
		p := b.panelOf(10)
		b.dispatch(context.Background(), cb(10, p, fmt.Sprintf("pg:%d", n-1))) // ⏭
		if cur, _ = pageCounter(t, m); cur != n {
			t.Fatalf("%s ⏭: %d/%d", tc.cmd, cur, n)
		}
		if l := navLabels(m); l != "⏮ ◀" {
			t.Fatalf("%s на последней: %q", tc.cmd, l)
		}
		b.dispatch(context.Background(), cb(10, p, "pg:0")) // ⏮
		if cur, _ = pageCounter(t, m); cur != 1 {
			t.Fatalf("%s ⏮: %d/%d", tc.cmd, cur, n)
		}
		if l := navLabels(m); l != "▶ ⏭" {
			t.Fatalf("%s на первой: %q", tc.cmd, l)
		}
	}
}
