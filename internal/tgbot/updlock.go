package tgbot

// Пауза бота на время самообновления rtk (v0.1.21): с момента запуска обновления до перезапуска демона
// команды, кнопки и ввод текста не выполняются — пользователь получает короткое «⏳ Идёт обновление rtk…».
// Пауза автоматически снимается через updPauseMax (5 мин), чтобы бот никогда не зависал в ней навсегда.

import (
	"context"
	"log"
	"sync/atomic"
	"time"

	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/safe"
)

const updatingText = "⏳ Идёт обновление rtk, подожди полминуты"

var updPauseMax = 5 * time.Minute // переопределяется в тестах

type updPause struct {
	on        atomic.Bool
	startedAt atomic.Int64 // монотонные наносекунды включения паузы (+1)
	lastNote  atomic.Int64 // unix-время последнего сообщения «идёт обновление» в ответ на текст
}

func (b *Bot) updating() bool {
	if !b.upd.on.Load() {
		return false
	}
	if st := b.upd.startedAt.Load(); st > 0 && time.Duration(safe.MonoNano()+1-st) >= updPauseMax {
		// Предохранитель: перезапуск не произошёл за 5 минут — снимаем паузу автоматически.
		b.endUpdate()
		rlog.PersistEvent("обновление: пауза бота истекла (%v) — снята автоматически", updPauseMax)
		return false
	}
	return true
}

// beginUpdate включает паузу. false — обновление уже идёт (повторный запуск запрещён).
func (b *Bot) beginUpdate(chat, msg int64, tag string) bool {
	if !b.upd.on.CompareAndSwap(false, true) {
		return false
	}
	b.upd.startedAt.Store(safe.MonoNano() + 1)
	if b.Hooks.BeginUpdate != nil && !b.Hooks.BeginUpdate(chat, msg, tag) {
		b.upd.startedAt.Store(0)
		b.upd.on.Store(false)
		return false
	}
	log.Printf("обновление: бот приостановлен до перезапуска (%s)", tag)
	return true
}

func (b *Bot) endUpdate() {
	if b.Hooks.EndUpdate != nil {
		b.Hooks.EndUpdate()
	}
	b.upd.startedAt.Store(0)
	b.upd.on.Store(false)
}

// updBlockText — ответ на текст/команду во время обновления: не чаще одного сообщения в 15 с на весь бот.
func (b *Bot) updBlockText(ctx context.Context, chat int64) {
	now := time.Now().Unix()
	last := b.upd.lastNote.Load()
	if now-last < 15 || !b.upd.lastNote.CompareAndSwap(last, now) {
		return
	}
	b.sendNew(ctx, chat, updatingText, nil)
}
