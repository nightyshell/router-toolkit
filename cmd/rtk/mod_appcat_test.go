//go:build !no_pkg

package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/appcat"
)

func TestAppProgressTextAndTicker(t *testing.T) {
	if got := appProgressText("⬇️ Установка z2k", "скрипт установки", "Загрузка списков", 7*time.Second); got != "⏳ ⬇️ Установка z2k\nЭтап: скрипт установки\n› Загрузка списков\n⏱ Прошло: 7 с" {
		t.Fatalf("%q", got)
	}
	old := appTick
	appTick = 10 * time.Millisecond
	defer func() { appTick = old }()
	var mu sync.Mutex
	var shown []string
	show := func(s string) { mu.Lock(); shown = append(shown, s); mu.Unlock() }
	ctx, stop := appProgress(context.Background(), show, "⬇️ Установка z2k")
	mu.Lock()
	first := shown[0]
	mu.Unlock()
	if !strings.HasPrefix(first, "⏳ ⬇️ Установка z2k\nЭтап: Подготовка…") {
		t.Fatalf("%q", first)
	}
	appcat.ReporterOf(ctx)("скрипт установки", "")
	appcat.ReporterOf(ctx)("", "nfqws2 запущен")
	time.Sleep(60 * time.Millisecond) // долгий этап без вывода — тикер всё равно рисует
	stop()
	mu.Lock()
	n := len(shown)
	last := shown[n-1]
	mu.Unlock()
	if n < 3 || !strings.Contains(last, "Этап: скрипт установки\n› nfqws2 запущен") {
		t.Fatalf("%d %q", n, last)
	}
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(shown) != n {
		t.Fatal("тик после stop()")
	}
}
