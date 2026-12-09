// Package rlog: небольшой журнал демона с ротацией (/opt/var/log/rtk.log, ~256 КБ и одна старая копия).
// Пишет и стандартный log, и stdout/stderr процесса (их rc.func отправляет в /dev/null), поэтому в журнал
// попадают и паники. Секреты (токены, пароли, ключи доступа) сюда писать нельзя.
package rlog

import (
	"log"
	"os"
	"path/filepath"
	"sync"
)

const (
	DefaultPath = "/opt/var/log/rtk.log"
	maxSize     = 256 << 10
)

type writer struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

var std *writer

// Setup открывает журнал и перенаправляет в него log, stdout и stderr. Ошибка не критична: без журнала всё работает.
func Setup(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	w := &writer{path: path}
	if err := w.open(); err != nil {
		return err
	}
	std = w
	log.SetOutput(w)
	log.SetFlags(log.LstdFlags)
	// stdout/stderr → тот же файл (паника, вывод сторонних библиотек)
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
	if w.size+int64(len(p)) > maxSize {
		w.rotate()
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// rotate: rtk.log → rtk.log.1 (старая копия удаляется). Дескрипторы 1 и 2 переключаются на новый файл.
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

// Event пишет строку вида «tunnel: …» и в журнал, и (через log) туда же.
func Event(format string, a ...any) {
	log.Printf(format, a...)
}
