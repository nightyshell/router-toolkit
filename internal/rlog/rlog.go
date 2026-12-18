// Package rlog: журнал демона с минимальной записью на NAND (встроенную флешку роутера).
//
// Живой журнал пишется в tmpfs (/tmp/rtk.log) или на USB-накопитель (<usb>/rtk-logs/rtk.log), если он
// смонтирован — на внутреннюю флешку (/opt) ничего не льётся. Лимит размера задаётся по бюджету RAM
// (64 / 128 / 256 КиБ, одна старая копия .1).
// Только важные события (старт, паника, перезапуск сторожем, обновление, смена настроек владельцем)
// дописываются через PersistEvent в /opt/var/log/rtk-events.log (не более 64 КиБ).
// Секреты (токены, пароли, ключи доступа) сюда писать нельзя.
package rlog

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	DefaultPath   = "/tmp/rtk.log"
	EventsPath    = "/opt/var/log/rtk-events.log"
	defaultMax    = 128 << 10
	eventsMaxSize = 64 << 10
)

type writer struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	f       *os.File
	size    int64
}

var (
	std       *writer
	eventsMu  sync.Mutex
	eventsDst = EventsPath
)

// PickLogPath выбирает место для живого журнала: если смонтирован USB-раздел
// (передаются точки монтирования), пишем в <usb>/rtk-logs/rtk.log; иначе в tmpfs (/tmp/rtk.log).
func PickLogPath(usbMounts ...string) string {
	for _, m := range usbMounts {
		if m == "" {
			continue
		}
		if st, err := os.Stat(m); err == nil && st.IsDir() {
			dir := filepath.Join(m, "rtk-logs")
			if os.MkdirAll(dir, 0o755) == nil {
				return filepath.Join(dir, "rtk.log")
			}
		}
	}
	return DefaultPath
}

// Setup открывает журнал с лимитом по умолчанию (128 КиБ).
func Setup(path string) error {
	return SetupWithLimit(path, defaultMax)
}

// SetupWithLimit открывает журнал, задаёт лимит ротации и перенаправляет log, stdout и stderr.
func SetupWithLimit(path string, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = defaultMax
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	w := &writer{path: path, maxSize: maxBytes}
	if err := w.open(); err != nil {
		return err
	}
	std = w
	log.SetOutput(w)
	log.SetFlags(log.LstdFlags)
	redirectStdio(w.f)
	return nil
}

func (w *writer) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	w.f = f
	if st != nil {
		w.size = st.Size()
	}
	return nil
}

func (w *writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return len(p), nil
	}
	if w.size+int64(len(p)) > w.maxSize {
		w.rotate()
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *writer) rotate() {
	w.f.Close()
	_ = os.Remove(w.path + ".1")
	_ = os.Rename(w.path, w.path+".1")
	if err := w.open(); err != nil {
		w.f = nil
		return
	}
	redirectStdio(w.f)
}

// Event пишет строку в живой журнал.
func Event(format string, a ...any) {
	log.Printf(format, a...)
}

// PersistEvent пишет важное событие в живой журнал И в постоянный файл важных событий (≤ 64 КиБ).
func PersistEvent(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	log.Print(msg)
	eventsMu.Lock()
	defer eventsMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(eventsDst), 0o755); err != nil {
		return
	}
	if st, err := os.Stat(eventsDst); err == nil && st.Size() > eventsMaxSize {
		_ = os.Remove(eventsDst + ".1")
		_ = os.Rename(eventsDst, eventsDst+".1")
	}
	f, err := os.OpenFile(eventsDst, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006/01/02 15:04:05"), msg)
	f.Close()
}
