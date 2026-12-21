package storage

import (
	"context"
	"testing"
)

func TestRWTestWithProgress(t *testing.T) {
	var ps []Progress
	r := RWTestWithProgress(context.Background(), t.TempDir(), 2, func(p Progress) { ps = append(ps, p) })
	if !r.OK || r.Err != "" {
		t.Fatalf("тест: %+v", r)
	}
	step, last := 0, uint64(0)
	saw := map[int]bool{}
	for _, p := range ps {
		if p.Step < step || p.Steps != 3 {
			t.Fatalf("этапы не по порядку: %+v", ps)
		}
		if p.Step != step {
			step, last = p.Step, 0
		}
		if p.Done < last || p.Done > p.Total && p.Total > 0 {
			t.Fatalf("прогресс не монотонный: %+v", p)
		}
		last = p.Done
		saw[p.Step] = true
		if p.Step == 2 && p.Total != 0 {
			t.Fatal("fsync — без процента")
		}
	}
	end := func(s int) Progress {
		var e Progress
		for _, p := range ps {
			if p.Step == s {
				e = p
			}
		}
		return e
	}
	if !saw[1] || !saw[2] || !saw[3] || end(1).Done != 2<<20 || end(3).Done != 2<<20 || end(3).Total != 2<<20 || end(1).Stage != "Запись (в кэш ОС)" {
		t.Fatalf("итог: %+v %+v", end(1), end(3))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := RWTestWithProgress(ctx, t.TempDir(), 1, nil); r.Err != "прервано" {
		t.Fatalf("отмена: %+v", r)
	}
}

func TestStageNamesAndContext(t *testing.T) {
	var got []string
	ctx := WithProgress(context.Background(), func(p Progress) { got = append(got, p.Stage) })
	for _, s := range PrepareSteps("sdz", Plan(PlanOptions{DiskBytes: 32e9, Preset: PresetAppsSwapData}), true) {
		stage(ctx, 1, 1, stepName(s))
	}
	want := []string{"Создание таблицы разделов (GPT)…", "Создание раздела APPS…", "Создание раздела SWAP…", "Создание раздела DATA…",
		"Перечитывание таблицы разделов…", "Форматирование ext4 sdz1…", "Создание swap на sdz2…", "Форматирование ext4 sdz3…"}
	if len(got) != len(want) {
		t.Fatalf("%q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%d: %q", i, got[i])
		}
	}
	report(context.Background(), Progress{}) // без функции — ничего
	if ProgressOf(context.Background()) != nil || ProgressOf(ctx) == nil {
		t.Fatal("ProgressOf")
	}
}

func TestFormatReportsStages(t *testing.T) {
	fakeOps(t)
	var got []string
	ctx := WithProgress(context.Background(), func(p Progress) { got = append(got, p.Stage) })
	if err := FormatPart(ctx, "sdb1", FmtExt4, "DATA", nil2()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != "Форматирование ext4…" {
		t.Fatalf("%q", got)
	}
}

func nil2() *discard { return &discard{} }

type discard struct{}

func (*discard) Write(b []byte) (int, error) { return len(b), nil }
