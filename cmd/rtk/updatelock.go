package main

// Блокировка на время самообновления rtk (v0.1.21).
// Файл <runDir>/rtk-updating (/tmp/rtk-run, tmpfs) пишется в момент запуска обновления и читается новым демоном после перезапуска:
// так он знает, что обновление только что было, и может отредактировать сообщение о ходе обновления.
// Блокировка старше 5 минут считается брошенной (обновление не дошло до перезапуска, демон упал и т. п.):
// она игнорируется и удаляется, поэтому сторож и бот продолжают работать как обычно.

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var (
	updateLockPath = filepath.Join(runDir, "rtk-updating")
	updateLockMax  = 5 * time.Minute
	updNow         = time.Now

	updActive atomic.Bool // этот процесс сам запустил обновление (до перезапуска)
)

// updateLock — содержимое файла блокировки.
type updateLock struct {
	At       time.Time
	Up       int64 // /proc/uptime в момент записи
	hasUp    bool  // в файле есть up= (нет — файл старой версии)
	From, To string
	Chat     int64
	Msg      int64
}

func writeUpdateLock(l updateLock) error {
	if l.At.IsZero() {
		l.At = updNow()
	}
	if err := os.MkdirAll(filepath.Dir(updateLockPath), 0o755); err != nil {
		return err
	}
	s := fmt.Sprintf("ts=%d\nfrom=%s\nto=%s\nchat=%d\nmsg=%d\n", l.At.Unix(), l.From, l.To, l.Chat, l.Msg)
	if !l.hasUp {
		if u := uptimeSec(); u >= 0 {
			l.Up, l.hasUp = u, true
		}
	}
	if l.hasUp {
		s += fmt.Sprintf("up=%d\n", l.Up) // монотонное время записи: возраст не зависит от перевода часов
	}
	tmp := updateLockPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(s), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, updateLockPath)
}

func clearUpdateLock() {
	if err := os.Remove(updateLockPath); err != nil && !os.IsNotExist(err) {
		log.Printf("обновление: не удалось убрать блокировку: %v", err)
	}
}

// readUpdateLock читает блокировку. stale=true — файл есть, но старше 5 минут (или испорчен): он удаляется.
func readUpdateLock() (l updateLock, ok, stale bool) {
	f, err := os.Open(updateLockPath)
	if err != nil {
		return l, false, false
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, _ := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		switch k {
		case "up":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				l.Up, l.hasUp = n, true
			}
		case "ts":
			n, _ := strconv.ParseInt(v, 10, 64)
			l.At = time.Unix(n, 0)
		case "from":
			l.From = v
		case "to":
			l.To = v
		case "chat":
			l.Chat, _ = strconv.ParseInt(v, 10, 64)
		case "msg":
			l.Msg, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	f.Close()
	age := updNow().Sub(l.At)
	if l.hasUp {
		if now := uptimeSec(); now >= 0 {
			// Монотонный возраст: скачок часов после загрузки (NTP) не делает свежую блокировку «брошенной».
			age = time.Duration(now-l.Up) * time.Second
			if age < 0 {
				age = 0
			}
		}
	}
	if age < 0 {
		// Часы переведены назад: возраст неизвестен, блокировку не удаляем.
		age = 0
	}
	if l.At.IsZero() || age > updateLockMax {
		clearUpdateLock()
		return l, false, true
	}
	return l, true, false
}

// updatePaused — идёт ли обновление: этот процесс его запустил или есть свежая блокировка.
// Фоновые модули (отладка, туннели доступа) на это время не меняют состояние.
func updatePaused() bool {
	if updActive.Load() {
		return true
	}
	_, ok, _ := readUpdateLock()
	return ok
}

// beginUpdate — отметить начало обновления. false — обновление уже идёт.
func beginUpdate(from, to string, chat, msg int64) bool {
	if !updActive.CompareAndSwap(false, true) {
		return false
	}
	if _, ok, _ := readUpdateLock(); ok {
		updActive.Store(false)
		return false
	}
	if err := writeUpdateLock(updateLock{From: from, To: to, Chat: chat, Msg: msg}); err != nil {
		log.Printf("обновление: блокировка не записана: %v", err)
	}
	log.Printf("обновление: начато %s → %s, бот и фоновые изменения приостановлены", from, to)
	return true
}

// endUpdateFailed — обновление не удалось (до перезапуска): снять блокировку.
func endUpdateFailed() {
	clearUpdateLock()
	updActive.Store(false)
	log.Printf("обновление: не удалось, блокировка снята")
}
