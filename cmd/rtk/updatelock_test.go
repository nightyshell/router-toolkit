//go:build !no_tgbot

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func lockTmp(t *testing.T) {
	old := updateLockPath
	updateLockPath = filepath.Join(t.TempDir(), "rtk-updating")
	updActive.Store(false)
	t.Cleanup(func() { updateLockPath = old; updActive.Store(false) })
}

func TestUpdateLockRoundTrip(t *testing.T) {
	lockTmp(t)
	if !beginUpdate("v0.1.20-dev", "v0.1.21-dev", 10, 55) {
		t.Fatal("первое обновление отклонено")
	}
	if beginUpdate("v0.1.20-dev", "v0.1.21-dev", 10, 55) {
		t.Fatal("второе обновление разрешено")
	}
	if !updatePaused() {
		t.Fatal("фон не приостановлен")
	}
	updateProgress(10, 77)
	l, ok, stale := readUpdateLock()
	if !ok || stale || l.From != "v0.1.20-dev" || l.To != "v0.1.21-dev" || l.Chat != 10 || l.Msg != 77 {
		t.Fatalf("%+v ok=%v stale=%v", l, ok, stale)
	}
	endUpdateFailed()
	if _, err := os.Stat(updateLockPath); !os.IsNotExist(err) {
		t.Fatal("блокировка не удалена")
	}
	if updatePaused() {
		t.Fatal("пауза осталась после неудачи")
	}
}

func TestUpdateLockStale(t *testing.T) {
	lockTmp(t)
	// брошенная блокировка: и часы, и монотонное время записи — 6 минут назад
	if err := writeUpdateLock(updateLock{At: time.Now().Add(-6 * time.Minute), Up: uptimeSec() - 360, hasUp: true, From: "a", To: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, stale := readUpdateLock(); ok || !stale {
		t.Fatalf("старая блокировка не признана брошенной: ok=%v stale=%v", ok, stale)
	}
	if _, err := os.Stat(updateLockPath); !os.IsNotExist(err) {
		t.Fatal("брошенная блокировка не удалена")
	}
	if updatePaused() {
		t.Fatal("брошенная блокировка держит паузу")
	}
	// 4 минуты — ещё действует
	_ = writeUpdateLock(updateLock{At: time.Now().Add(-4 * time.Minute)})
	if _, ok, _ := readUpdateLock(); !ok {
		t.Fatal("свежая блокировка отброшена")
	}
	// испорченный файл
	_ = os.WriteFile(updateLockPath, []byte("мусор"), 0o644)
	if _, ok, stale := readUpdateLock(); ok || !stale {
		t.Fatal("испорченный файл принят")
	}
}

func TestUpdateOutcome(t *testing.T) {
	l := updateLock{From: "v0.1.20-dev", To: "v0.1.21-dev"}
	if got := updateOutcome(l, "", "v0.1.21-dev"); got != "✅ <b>rtk обновлён v0.1.20-dev → v0.1.21-dev</b>" {
		t.Fatalf("%q", got)
	}
	if got := updateOutcome(l, "rollback v0.1.21-dev", "v0.1.20-dev"); got != "⚠️ <b>Обновление не удалось, вернулась v0.1.20-dev</b>" {
		t.Fatalf("%q", got)
	}
	if got := updateOutcome(l, "", "v0.1.20-dev"); got != "⚠️ <b>Обновление не удалось, вернулась v0.1.20-dev</b>" {
		t.Fatalf("версия не сменилась, а отката нет: %q", got)
	}
}

func TestBackgroundPausedDuringUpdate(t *testing.T) {
	lockTmp(t)
	if updatePaused() {
		t.Fatal("пауза без обновления")
	}
	_ = writeUpdateLock(updateLock{From: "a", To: "b"})
	if !updatePaused() {
		t.Fatal("свежая блокировка не ставит фон на паузу")
	}
	// сверка отладки во время паузы ничего не делает (не падает и не меняет состояние)
	debugReconcile()
}

// Скачок часов вперёд (NTP после загрузки) не делает свежую блокировку брошенной.
func TestUpdateLockClockJump(t *testing.T) {
	lockTmp(t)
	if err := writeUpdateLock(updateLock{From: "a", To: "b"}); err != nil {
		t.Fatal(err)
	}
	old := updNow
	updNow = func() time.Time { return old().Add(30 * time.Minute) }
	defer func() { updNow = old }()
	if _, ok, stale := readUpdateLock(); !ok || stale {
		t.Fatalf("свежая блокировка удалена после скачка часов: ok=%v stale=%v", ok, stale)
	}
}
