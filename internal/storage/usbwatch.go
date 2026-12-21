package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Лёгкий сторож USB для монитора уведомлений: без внешних процессов, без записи куда-либо,
// с постоянным маленьким буфером.

// ParseUSBMounts разбирает /proc/mounts: разделы USB (/dev/sd*) под /tmp/mnt → метка (имя каталога) → ro.
func ParseUSBMounts(data []byte) map[string]bool {
	m := map[string]bool{}
	for len(data) > 0 {
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			line, data = data, nil
		}
		f := bytes.Fields(line)
		if len(f) < 4 || !bytes.HasPrefix(f[0], []byte("/dev/sd")) || !bytes.HasPrefix(f[1], []byte("/tmp/mnt/")) {
			continue
		}
		label := string(f[1][len("/tmp/mnt/"):])
		if label == "" || bytes.IndexByte(f[1][len("/tmp/mnt/"):], '/') >= 0 {
			continue
		}
		ro := false
		for _, o := range bytes.Split(f[3], []byte(",")) {
			if string(o) == "ro" {
				ro = true
			}
		}
		m[label] = ro
	}
	return m
}

// opUntil — до какого момента (unix-секунды) идут или недавно шли собственные операции rtk с разделами
// (отключение, форматирование, разметка): исчезновение раздела в это время — не авария.
var opUntil atomic.Int64

const opGrace = 3 * time.Minute

func markOp() { opUntil.Store(time.Now().Add(opGrace).Unix()) }

// MarkOp — для операций с разделами вне этого пакета.
func MarkOp() { markOp() }

// OpRecent — rtk сам сейчас (или только что) менял разделы.
func OpRecent() bool { return time.Now().Unix() < opUntil.Load() }

var kmsgSd = regexp.MustCompile(`\bsd[a-z]\d*\b`)

// KmsgUSBErrLine — строка журнала ядра про ошибку USB-диска: упоминает sdX и ошибку ввода-вывода/ФС
// или перемонтирование только для чтения.
func KmsgUSBErrLine(s string) bool {
	if !kmsgSd.MatchString(s) {
		return false
	}
	l := strings.ToLower(s)
	return strings.Contains(l, "error") || strings.Contains(l, "read-only")
}

// KmsgTail читает только НОВЫЕ записи /dev/kmsg (история загрузки пропускается) фиксированным буфером.
// Если /dev/kmsg недоступен — молча ничего не делает.
type KmsgTail struct {
	f    *os.File
	dead bool
	buf  [2048]byte
}

// Poll возвращает последнюю новую строку об ошибке USB-диска ("" — нет) и сколько таких строк пришло.
func (k *KmsgTail) Poll() (string, int) {
	if k.dead {
		return "", 0
	}
	if k.f == nil {
		f, err := os.OpenFile("/dev/kmsg", os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			k.dead = true
			return "", 0
		}
		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			f.Close()
			k.dead = true
			return "", 0
		}
		k.f = f
		return "", 0
	}
	return k.drain(k.f)
}

func (k *KmsgTail) drain(r io.Reader) (string, int) {
	last, n := "", 0
	for i := 0; i < 512; i++ { // не больше 512 записей за опрос
		c, err := r.Read(k.buf[:])
		if c > 0 {
			rec := k.buf[:c]
			if j := bytes.IndexByte(rec, ';'); j >= 0 { // «prio,seq,ts,flags;текст»
				rec = rec[j+1:]
			}
			if j := bytes.IndexByte(rec, '\n'); j >= 0 {
				rec = rec[:j]
			}
			if s := string(rec); KmsgUSBErrLine(s) {
				last, n = s, n+1
			}
		}
		if err != nil {
			if errors.Is(err, syscall.EPIPE) { // записи перезаписаны — продолжаем
				continue
			}
			break // EAGAIN — новых нет
		}
		if c == 0 {
			break
		}
	}
	return last, n
}
