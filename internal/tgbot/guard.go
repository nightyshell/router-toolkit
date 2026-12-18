package tgbot

import (
	"context"
	"log"
	"runtime"
	"time"

	"github.com/nightyshell/router-toolkit/internal/safe"
)

// Защита от «бот замолчал»: паника или зависание одного обработчика не должны останавливать приём команд.

const (
	busyMax     = 5 * time.Minute  // «занято» дольше этого считается зависшей командой: чат освобождается
	dispatchMax = 45 * time.Second // обработчик обновления дольше этого не держит цикл опроса
)

// busyTake занимает чат под команду; false — предыдущая ещё выполняется (и не зависла).
func (b *Bot) busyTake(chat int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy == nil {
		b.busy = map[int64]bool{}
	}
	if b.busyAt == nil {
		b.busyAt = map[int64]time.Time{}
	}
	if b.busy[chat] {
		if time.Since(b.busyAt[chat]) < busyMax {
			return false
		}
		log.Printf("tg: команда в чате %d выполняется дольше %v — считаю зависшей, чат освобождён", chat, busyMax)
	}
	b.busy[chat] = true
	b.busyAt[chat] = time.Now()
	return true
}

func (b *Bot) busyDone(chat int64) {
	b.mu.Lock()
	delete(b.busy, chat)
	delete(b.busyAt, chat)
	b.mu.Unlock()
}

// guardPanic — `defer b.guardPanic(ctx, chat, "имя")`: паника пишется в журнал, пользователю — короткое сообщение.
func (b *Bot) guardPanic(ctx context.Context, chat int64, what string) {
	if p := recover(); p != nil {
		safe.Report(what, p)
		b.tellInternal(chat)
	}
}

func (b *Bot) tellInternal(chat int64) {
	if chat == 0 {
		return
	}
	defer safe.Recover("tgbot/tellInternal")
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b.sendNew(c, chat, "⚠️ Внутренняя ошибка при выполнении (записана в журнал rtk). Бот работает — откройте меню и повторите.",
		[][]button{{{"🏠 Меню", "nm:"}}})
}

// updateChat — чат, из которого пришло обновление (0, если не определить).
func updateChat(u update) int64 {
	switch {
	case u.Message != nil:
		return u.Message.Chat.ID
	case u.Callback != nil && u.Callback.Message != nil:
		return u.Callback.Message.Chat.ID
	}
	return 0
}

// dispatchGuarded обрабатывает обновление в отдельной горутине с перехватом паники; если обработчик завис,
// цикл опроса идёт дальше (в журнал пишется сводка стеков горутин).
func (b *Bot) dispatchGuarded(ctx context.Context, u update) {
	hctx, hcancel := context.WithTimeout(ctx, dispatchMax)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer hcancel()
		defer b.guardPanic(ctx, updateChat(u), "обработчик обновления")
		b.dispatch(hctx, u)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(dispatchMax):
		hcancel()
		buf := make([]byte, 12<<10)
		buf = buf[:runtime.Stack(buf, true)]
		log.Printf("tg: обработчик обновления %d не завершился за %v, продолжаю опрос Telegram. Стеки горутин:\n%s", u.UpdateID, dispatchMax, buf)
	}
}
