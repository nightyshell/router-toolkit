// Package safe: паника в любой горутине демона роняет весь процесс (и бот замолкает навсегда), поэтому
// каждая горутина и каждый обработчик обновления Telegram запускаются через Go/Run/Recover:
// паника попадает в журнал (живой журнал /tmp/rtk.log) со стеком, демон продолжает работать.
package safe

import (
	"fmt"
	"log"
	"runtime/debug"
	"sync/atomic"
	"time"
)

var progress atomic.Int64 // монотонные наносекунды последнего «признака жизни» цикла опроса Telegram (+1)

// MonoNano — монотонное время (нс с запуска процесса). В отличие от time.Now().Unix() не прыгает,
// когда NTP переводит системные часы (после загрузки часы роутера часто отстают на десятки минут).
var monoStart = time.Now()

func MonoNano() int64 { return int64(time.Since(monoStart)) }

// Progress отмечает, что основной цикл бота жив (вызывается на каждой итерации опроса).
func Progress() { progress.Store(MonoNano() + 1) }

// SinceProgress — сколько прошло с последней отметки; 0, если отметок ещё не было.
func SinceProgress() time.Duration {
	p := progress.Load()
	if p == 0 {
		return 0
	}
	d := time.Duration(MonoNano() + 1 - p)
	if d < 0 {
		return 0
	}
	return d
}

func Report(what string, p any) {
	st := debug.Stack()
	if len(st) > 3500 {
		st = st[:3500]
	}
	log.Printf("ПАНИКА в %s: %v (демон продолжает работу)\n%s", what, p, st)
}

// Recover вызывается как `defer safe.Recover("имя")`: перехватывает панику и пишет её в журнал.
func Recover(what string) {
	if p := recover(); p != nil {
		Report(what, p)
	}
}

// Run выполняет fn и возвращает ошибку вместо паники.
func Run(what string, fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			Report(what, p)
			err = fmt.Errorf("внутренняя ошибка: %v", p)
		}
	}()
	fn()
	return nil
}

// Go запускает fn в горутине с перехватом паники.
func Go(what string, fn func()) {
	go func() {
		defer Recover(what)
		fn()
	}()
}
