package main

import (
	"log"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/rotnotify"
)

// Смена адресов туннелей в открытой сессии (доступ для отладки, «Открыть доступ»): бесплатные туннели
// (pinggy, localhost.run…) живут около часа и переподключаются с новым адресом. Основное сообщение сессии
// правится на месте, а о смене приходит ОДНО тихое сообщение (disable_notification) со свежими ссылками.

var (
	rotWindow = 8 * time.Second // смены нескольких провайдеров подряд — одним сообщением
	rotGrace  = 2 * time.Minute // старт сессии: первые адреса — не смена

	silentMu   sync.Mutex
	silentSend func(chat int64, text string, buttons [][][2]string, asHTML bool) error
)

// setSilentSender — бот (в демоне) даёт функцию тихой отправки.
func setSilentSender(f func(chat int64, text string, buttons [][][2]string, asHTML bool) error) {
	silentMu.Lock()
	silentSend = f
	silentMu.Unlock()
}

// sendSilent — тихое сообщение в чат сессии (buttons — кнопки над «🏠 Меню»; asHTML — текст в HTML);
// без бота (CLI) — ничего.
func sendSilent(what string, chat int64, text string, buttons [][][2]string, asHTML bool) {
	silentMu.Lock()
	f := silentSend
	silentMu.Unlock()
	if f == nil || chat == 0 || text == "" {
		return
	}
	if err := f(chat, text, buttons, asHTML); err != nil {
		log.Printf("%s: тихое уведомление о новых адресах не доставлено: %v", what, err)
	}
}

func newRotTracker(fire func()) *rotnotify.Tracker { return rotnotify.New(rotWindow, rotGrace, fire) }
