package tgbot

// Пауза бота на время самообновления rtk (v0.1.21): с момента запуска обновления до перезапуска демона
// команды, кнопки и ввод текста не выполняются — пользователь получает короткое «⏳ Идёт обновление rtk…».

import (
	"context"
	"log"
	"sync/atomic"
	"time"
)

const updatingText = "⏳ Идёт обновление rtk, подожди полминуты"

type updPause struct {
	on       atomic.Bool
	lastNote atomic.Int64 // unix-время последнего сообщения «идёт обновление» в ответ на текст
}

func (b *Bot) updating() bool { return b.upd.on.Load() }

// beginUpdate включает паузу. false — обновление уже идёт (повторный запуск запрещён).
func (b *Bot) beginUpdate(chat, msg int64, tag string) bool {
	if !b.upd.on.CompareAndSwap(false, true) {
		return false
	}
	if b.Hooks.BeginUpdate != nil && !b.Hooks.BeginUpdate(chat, msg, tag) {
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
