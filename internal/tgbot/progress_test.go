package tgbot

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProgressText(t *testing.T) {
	if progressBar(10<<20, 16<<20) != "[██████░░░░] 62%" || progressBar(5, 0) != "" || progressBar(20, 10) != "[██████████] 100%" {
		t.Fatal(progressBar(10<<20, 16<<20))
	}
	got := progressText(ActProgress{Title: "⚡ Тест скорости sdb1 (16 МБ)", Step: 1, Steps: 3, Stage: "Запись", Done: 10 << 20, Total: 16 << 20, Rate: 4.2e6}, 6500*time.Millisecond)
	want := "⏳ <b>⚡ Тест скорости sdb1 (16 МБ)</b>\nЭтап 1/3 · Запись\n[██████░░░░] 62% · 10.0 / 16.0 MiB · 4.2 МБ/с\n⏱ Прошло: 6 с"
	if !strings.HasSuffix(got, want) || !strings.HasPrefix(got, "⚙️ Управление › 💾 Накопители и USB\n\n") {
		t.Fatalf("%q", got)
	}
	got = progressText(ActProgress{Title: "x", Step: 2, Steps: 3, Stage: "Сброс кэша на диск (fsync)"}, 11*time.Second)
	if !strings.HasSuffix(got, "Этап 2/3 · Сброс кэша на диск (fsync)\n⏱ Прошло: 11 с") || strings.Contains(got, "%") {
		t.Fatalf("%q", got)
	}
}

// Ход обновляется в том же окне с ограничением частоты, а после итога правок хода нет.
func TestStorageProgressLiveAndCleanStop(t *testing.T) {
	ot, oe, os := progTick, progEvery, progStage
	progTick, progEvery, progStage = 5*time.Millisecond, 30*time.Millisecond, 10*time.Millisecond
	defer func() { progTick, progEvery, progStage = ot, oe, os }()
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks.DebugAllowed = func(int64) bool { return true }
	b.Hooks.StorageView = func(_ context.Context, path string) (string, [][][2]string) {
		return "💾 итог[" + path + "]", nil
	}
	finished := make(chan struct{})
	b.Hooks.StorageAct = func(_ context.Context, act string, out io.Writer, prog func(ActProgress)) (string, error) {
		for i := 0; i <= 16; i++ {
			prog(ActProgress{Title: "⚡ Тест", Step: 1, Steps: 3, Stage: "Запись", Done: uint64(i) << 20, Total: 16 << 20})
			time.Sleep(10 * time.Millisecond)
		}
		prog(ActProgress{Title: "⚡ Тест", Step: 2, Steps: 3, Stage: "Сброс кэша на диск (fsync)"})
		time.Sleep(40 * time.Millisecond)
		close(finished)
		return "p:sdb1", nil
	}
	ctx := context.Background()
	b.liveMenu(ctx, 1, "")
	sends := m.count("sendMessage")
	b.onButton(ctx, 1, b.panelOf(1), "sa:rw:sdb1")
	<-finished
	waitText(t, m, "итог[p:sdb1]")
	time.Sleep(60 * time.Millisecond) // поздних правок хода быть не должно
	var texts []string
	for _, c := range m.all() {
		if c.Method == "editMessageText" {
			texts = append(texts, c.Form["text"])
		}
	}
	lastT := texts[len(texts)-1]
	if !strings.Contains(lastT, "итог[p:sdb1]") || !strings.Contains(lastT, "✅ Готово.") {
		t.Fatalf("последняя правка — не итог: %q", lastT)
	}
	prog, pct, fsync := 0, false, false
	for i, x := range texts {
		if strings.Contains(x, "⏳ <b>⚡ Тест</b>") {
			prog++
			pct = pct || strings.Contains(x, "%")
			fsync = fsync || strings.Contains(x, "Этап 2/3 · Сброс кэша")
		}
		if i > 0 && x == texts[i-1] {
			t.Fatal("одинаковый текст отправлен дважды")
		}
	}
	if prog < 2 || prog > 12 || !pct || !fsync {
		t.Fatalf("правок хода %d (процент %v, fsync %v)", prog, pct, fsync)
	}
	if m.count("sendMessage") != sends {
		t.Fatal("ход — в том же окне")
	}
}

// Быстрая запись в кэш, затем долгий блокирующий fsync без обратных вызовов: экран всё равно
// показывает этап fsync и растущее «Прошло» (тикер), первый экран уже с названием, контекст
// обработчика отменяется сразу (как в dispatchGuarded), а после итога правок хода нет.
func TestStorageProgressBlockingStage(t *testing.T) {
	ot, oe, os, oc := progTick, progEvery, progStage, progClock
	progTick, progEvery, progStage = 5*time.Millisecond, 30*time.Millisecond, 10*time.Millisecond
	var ticks atomic.Int64
	base := time.Unix(0, 0)
	progClock = func() time.Time { return base.Add(time.Duration(ticks.Add(1)) * time.Second) }
	defer func() { progTick, progEvery, progStage, progClock = ot, oe, os, oc }()
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks.DebugAllowed = func(int64) bool { return true }
	b.Hooks.StorageView = func(_ context.Context, path string) (string, [][][2]string) {
		return "💾 итог[" + path + "]", nil
	}
	b.Hooks.StorageTitle = func(act string) string { return "⚡ Тест скорости sdb1 (16 МБ)" }
	release := make(chan struct{})
	finished := make(chan struct{})
	b.Hooks.StorageAct = func(ctx context.Context, act string, out io.Writer, prog func(ActProgress)) (string, error) {
		for i := 0; i <= 16; i++ { // «запись» в кэш — мгновенно
			prog(ActProgress{Step: 1, Steps: 3, Stage: "Запись", Done: uint64(i) << 20, Total: 16 << 20})
		}
		prog(ActProgress{Step: 2, Steps: 3, Stage: "Сброс кэша на диск (fsync)"})
		<-release // fsync блокирует, обратных вызовов нет
		if ctx.Err() != nil {
			t.Error("действие получило отменённый контекст обработчика")
		}
		close(finished)
		return "p:sdb1", nil
	}
	b.liveMenu(context.Background(), 1, "")
	hctx, hcancel := context.WithCancel(context.Background())
	b.onButton(hctx, 1, b.panelOf(1), "sa:rw:sdb1")
	hcancel() // обработчик обновления вернулся
	edits := func() []string {
		var r []string
		for _, c := range m.all() {
			if c.Method == "editMessageText" {
				r = append(r, c.Form["text"])
			}
		}
		return r
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		n := 0
		for _, x := range edits() {
			if strings.Contains(x, "Этап 2/3 · Сброс кэша на диск (fsync)") {
				n++
			}
		}
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("тикер не обновляет экран во время fsync: %q", edits())
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	<-finished
	waitText(t, m, "итог[p:sdb1]")
	time.Sleep(60 * time.Millisecond)
	texts := edits()
	var first string
	for _, x := range texts {
		if strings.Contains(x, "⏳") {
			first = x
			break
		}
	}
	if !strings.Contains(first, "⏳ <b>⚡ Тест скорости sdb1 (16 МБ)</b>\nПодготовка…\n⏱ Прошло: ") {
		t.Fatalf("первый экран без названия: %q", first)
	}
	for _, x := range texts {
		if strings.Contains(x, "Начинаю") || strings.Contains(x, "<b>Выполняю</b>") {
			t.Fatalf("экран без названия действия: %q", x)
		}
	}
	prev := -1
	for _, x := range texts {
		if !strings.Contains(x, "Сброс кэша") {
			continue
		}
		i := strings.Index(x, "Прошло: ")
		var sec int
		if _, err := fmt.Sscanf(x[i+len("Прошло: "):], "%d", &sec); err != nil || sec <= prev {
			t.Fatalf("«Прошло» не растёт: %d после %d", sec, prev)
		}
		prev = sec
	}
	if l := texts[len(texts)-1]; !strings.Contains(l, "итог[p:sdb1]") || !strings.Contains(l, "✅ Готово.") {
		t.Fatalf("последняя правка — не итог: %q", l)
	}
}
