//go:build !no_pkg

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/core"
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

func TestZ2KCardStatusAndInfo(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	os.MkdirAll(filepath.Join(root, "tmp/mnt/APPS/rtk-apps/z2k/opt/zapret2/webpanel"), 0o755)
	os.Symlink("/tmp/mnt/APPS/rtk-apps/z2k/opt/zapret2", filepath.Join(root, "opt/zapret2"))
	st := z2kStatus(root)
	if !strings.Contains(st, "Файлы z2k: на USB «APPS»") || !strings.Contains(st, "Веб-панель: не установлена") || regexp.MustCompile(`(^|\s)/[a-z]`).MatchString(st) {
		t.Fatalf("%q", st)
	}
	if acts := z2kActs(root); len(acts) != 3 || acts[2].ID != "z2k:wpinstall" {
		t.Fatal(acts)
	}
	// панель установлена (через USB-симлинк нельзя — делаем настоящий каталог)
	os.Remove(filepath.Join(root, "opt/zapret2"))
	os.MkdirAll(filepath.Join(root, "opt/zapret2/webpanel"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/etc/init.d/S96z2k-webpanel"), nil, 0o755)
	if acts := z2kActs(root); len(acts) != 6 || acts[2].ID != "z2k:wpinfo" || acts[4].ID != "z2k:wpauthon" || acts[5].ID != "z2k:wpremove" {
		t.Fatal(acts)
	}
	old := z2kRoot
	z2kRoot = root
	defer func() { z2kRoot = old }()
	var out bytes.Buffer
	env := &core.Env{Out: &out}
	if err := z2kAction(context.Background(), env, "z2k:wpinfo"); err != nil || !strings.Contains(out.String(), ":8088/") || !strings.Contains(out.String(), "Вход по паролю: выключен") || strings.Contains(out.String(), "z2k menu") {
		t.Fatal(err, out.String())
	}
}

func TestZ2KCardTwoColumns(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	os.MkdirAll(filepath.Join(root, "opt/zapret2/webpanel"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/etc/init.d/S96z2k-webpanel"), nil, 0o755)
	acts := z2kActs(root)
	for i, a := range acts {
		if !a.Half {
			t.Fatalf("кнопка %q не в пол-ширины", a.Label)
		}
		if n := len([]rune(a.Label)); n > 20 {
			t.Errorf("длинная подпись %q (%d)", a.Label, n)
		}
		_ = i
	}
	if len(acts)%2 != 0 {
		t.Fatal("нечётное число — ряд останется неполным")
	}
	os.WriteFile(filepath.Join(root, "opt/zapret2/config"), []byte("Z2K_PANEL_AUTH=1\n"), 0o644)
	if a := z2kActs(root)[4]; a.ID != "z2k:wpauthoff" {
		t.Fatal(a)
	}
	txt := z2kPanelText(appcat.ReadZ2KPanel(root), "10.0.0.1")
	if !strings.Contains(txt, "веб-интерфейса роутера") || regexp.MustCompile(`(^|\s)/[a-z]`).MatchString(txt) {
		t.Fatal(txt)
	}
}
