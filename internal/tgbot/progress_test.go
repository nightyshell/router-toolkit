package tgbot

import (
	"context"
	"io"
	"strings"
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
