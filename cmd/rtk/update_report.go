//go:build !no_tgbot

package main

// Итог самообновления после перезапуска демона (v0.1.21).
// Если осталась свежая блокировка <runDir>/rtk-updating (/tmp/rtk-run, tmpfs), новый демон, подключившись к Telegram,
// снимает блокировку; об итоге сообщает единое уведомление startupUpdate (binary_notice.go).

import (
	"log"
	"strings"
)

// updateProgress запоминает сообщение о ходе обновления в файле блокировки.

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
