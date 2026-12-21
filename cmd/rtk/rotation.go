package main

import (
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/rotnotify"
)

// Смена адресов туннелей в открытой сессии (доступ для отладки, «Открыть доступ»): бесплатные туннели
// (pinggy, localhost.run…) живут около часа и переподключаются с новым адресом. Основное сообщение сессии
// правится на месте, а о смене бот НЕ пишет новых сообщений: новость (одна запись на сессию, повтор
// перезаписывает) показывается свёрнутым баннером над открытым меню; если открыт сам экран сессии — он
// просто обновляется.

var (
	rotWindow = 8 * time.Second // смены нескольких провайдеров подряд — одной новостью
	rotGrace  = 2 * time.Minute // старт сессии: первые адреса — не смена

	noticeMu sync.Mutex
	noticeFn func(chat int64, key, route, html string)
	routeFn  func(chat int64, route, html string, buttons [][][2]string)
)

// setNoticeSender — бот (в демоне) даёт функции: новость-баннер (key — тема, route — экран) и свежий экран
// живой сессии (правит окно, только если этот экран открыт).
func setNoticeSender(notice func(chat int64, key, route, html string), route func(chat int64, route, html string, buttons [][][2]string)) {
	noticeMu.Lock()
	noticeFn, routeFn = notice, route
	noticeMu.Unlock()
}

// postNotice — новость в баннер чата сессии; без бота (CLI) — ничего.
func postNotice(chat int64, key, route, html string) {
	noticeMu.Lock()
	f := noticeFn
	noticeMu.Unlock()
	if f == nil || chat == 0 || html == "" {
		return
	}
	f(chat, key, route, html)
}

// showRoute — свежее содержимое экрана сессии для окна меню (для перехода по ссылке из баннера).
func showRoute(chat int64, route, html string, buttons [][][2]string) {
	noticeMu.Lock()
	f := routeFn
	noticeMu.Unlock()
	if f == nil || chat == 0 {
		return
	}
	f(chat, route, html, buttons)
}

func accessRoute(app string) string { return "access_" + app }

func newRotTracker(fire func()) *rotnotify.Tracker { return rotnotify.New(rotWindow, rotGrace, fire) }
