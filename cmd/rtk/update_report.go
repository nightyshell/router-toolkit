//go:build !no_tgbot

package main

// Итог самообновления после перезапуска демона (v0.1.21).
// Если осталась свежая блокировка <runDir>/rtk-updating (/tmp/rtk-run, tmpfs), новый демон, подключившись к Telegram,
// правит сообщение о ходе обновления (или шлёт новое) и снимает блокировку.

import (
	"context"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// updateProgress запоминает сообщение о ходе обновления в файле блокировки.
var updReported atomic.Bool

func updateProgress(chat, msg int64) {
	l, ok, _ := readUpdateLock()
	if !ok {
		return
	}
	l.Chat, l.Msg = chat, msg
	if err := writeUpdateLock(l); err != nil {
		log.Printf("обновление: адрес сообщения не записан: %v", err)
	}
}

func sameVer(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v") && a != ""
}

// updateOutcome решает, что сообщить: текст, и было ли это обновление успешным.
// rollback — содержимое файла итога отката ("" — отката не было).
func updateOutcome(l updateLock, rollback, cur string) string {
	if rollback != "" || (l.To != "" && !sameVer(l.To, cur)) {
		return "⚠️ <b>Обновление не удалось, вернулась " + cur + "</b>"
	}
	from := l.From
	if from == "" {
		from = "прежняя версия"
	}
	return "✅ <b>rtk обновлён " + from + " → " + cur + "</b>"
}

// reportUpdateResult вызывается, когда бот подключился к Telegram.
func reportUpdateResult(env *core.Env, b *tgbot.Bot) {
	l, ok, stale := readUpdateLock()
	rollback := selfupdate.TakeResult(updDir())
	if stale {
		log.Printf("обновление: брошенная блокировка (старше %v) удалена", updateLockMax)
	}
	if !ok && rollback == "" {
		return
	}
	text := updateOutcome(l, rollback, version)
	menu := [][][2]string{{{"🏠 Меню", "nm:"}}}
	safe.Go("update_report", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		sent := false
		if ok && l.Chat != 0 && l.Msg > 0 {
			// правка сообщения о ходе обновления; если не вышло — новое сообщение
			sent = b.EditOrSend(ctx, l.Chat, l.Msg, text, menu)
		}
		for attempt := 0; !sent && attempt < 6; attempt++ {
			if err := b.NotifyMenu(ctx, text); err == nil {
				sent = true
				break
			}
			select {
			case <-ctx.Done():
				attempt = 6
			case <-time.After(15 * time.Second):
			}
		}
		if sent {
			log.Printf("обновление: итог сообщён: %s", strings.ReplaceAll(text, "\n", " "))
		} else {
			log.Printf("обновление: итог не удалось отправить в Telegram")
		}
		clearUpdateLock()
	})
}
