package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Progress — ход долгой операции: этап Step из Steps (Stage — по-русски), сделано Done из Total байт
// (Total == 0 — этап без процента: fsync, e2fsck…), Rate — текущая скорость, байт/с.
type Progress struct {
	Step, Steps int
	Stage       string
	Done, Total uint64
	Rate        float64
}

// ProgressFunc получает ход операции (вызывается часто — сама решает, когда показывать).
type ProgressFunc func(Progress)

type progKey struct{}

// WithProgress — контекст, через который операции модуля сообщают этапы.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	return context.WithValue(ctx, progKey{}, fn)
}

func report(ctx context.Context, p Progress) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(progKey{}).(ProgressFunc); ok && fn != nil {
		fn(p)
	}
}

// stage — именованный этап без процента.
func stage(ctx context.Context, step, steps int, name string) {
	report(ctx, Progress{Step: step, Steps: steps, Stage: name})
}

// rwChunk — порция теста скорости: процент виден даже на медленной флешке, памяти — 256 КиБ.
const rwChunk = 256 << 10

// RWTestWithProgress — RWTest с ходом: 1/3 запись (процент, скорость), 2/3 fsync, 3/3 чтение со сверкой.
func RWTestWithProgress(ctx context.Context, dir string, mb int, fn ProgressFunc) RWTestResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		fn = func(Progress) {}
	}
	r := RWTestResult{MB: mb}
	total := uint64(mb) << 20
	path := filepath.Join(dir, ".rtk-rwtest.bin")
	defer os.Remove(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	chunk := make([]byte, rwChunk)
	h := sha256.New()
	start := time.Now()
	rate := func(done uint64, t0 time.Time) float64 {
		if s := time.Since(t0).Seconds(); s > 0 {
			return float64(done) / s
		}
		return 0
	}
	fn(Progress{Step: 1, Steps: 3, Stage: "Запись (в кэш ОС)", Total: total})
	for done := uint64(0); done < total; {
		if ctx.Err() != nil {
			f.Close()
			r.Err = "прервано"
			return r
		}
		rand.Read(chunk)
		h.Write(chunk)
		if _, err := f.Write(chunk); err != nil {
			f.Close()
			r.Err = "запись: " + err.Error()
			return r
		}
		done += rwChunk
		fn(Progress{Step: 1, Steps: 3, Stage: "Запись (в кэш ОС)", Done: done, Total: total, Rate: rate(done, start)})
	}
	fn(Progress{Step: 2, Steps: 3, Stage: "Сброс кэша на диск (fsync)"})
	if err := f.Sync(); err != nil {
		f.Close()
		r.Err = "fsync: " + err.Error()
		return r
	}
	f.Close()
	r.WriteMBs = float64(mb) / time.Since(start).Seconds()
	want := h.Sum(nil)
	os.WriteFile("/proc/sys/vm/drop_caches", []byte("1"), 0) // best effort
	rf, err := os.Open(path)
	if err != nil {
		r.Err = err.Error()
		return r
	}
	defer rf.Close()
	start = time.Now()
	h2 := sha256.New()
	fn(Progress{Step: 3, Steps: 3, Stage: "Чтение", Total: total})
	var done uint64
	for {
		n, err := rf.Read(chunk)
		if n > 0 {
			h2.Write(chunk[:n])
			done += uint64(n)
			fn(Progress{Step: 3, Steps: 3, Stage: "Чтение", Done: done, Total: total, Rate: rate(done, start)})
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			r.Err = "чтение: " + err.Error()
			return r
		}
	}
	r.ReadMBs = float64(mb) / time.Since(start).Seconds()
	r.OK = bytes.Equal(want, h2.Sum(nil))
	if !r.OK {
		r.Err = "прочитанные данные не совпали с записанными — флешка повреждает данные"
	}
	return r
}

// ProgressOf — функция хода из контекста (nil — нет).
func ProgressOf(ctx context.Context) ProgressFunc {
	fn, _ := ctx.Value(progKey{}).(ProgressFunc)
	return fn
}
