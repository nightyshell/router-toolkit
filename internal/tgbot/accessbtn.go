package tgbot

import (
	"context"
)

// accessButton — «🔄 Обновить» (ar:<app>) и «⛔ Закрыть доступ» (ac:<app>) под сообщением об открытом доступе.
func (b *Bot) accessButton(ctx context.Context, chat, msg int64, kind, app string) {
	if kind == "ar" {
		if b.Hooks.AccessRefresh == nil || !b.Hooks.AccessRefresh(app) {
			b.EditMessage(chat, msg, "⚠️ Бот перезапускался — доступ закрыт, откройте заново.",
				[][][2]string{{{"🔓 Открыть доступ", "c:remote_open"}}, {{"◀️ Назад", "m:🔓 Удалённый доступ"}, {"🏠 Меню", "nm:"}}})
		}
		return
	}
	closed := b.Hooks.AccessClose != nil && b.Hooks.AccessClose(app)
	text := "⛔ Доступ закрыт."
	if !closed {
		text = "Доступ уже закрыт."
	}
	b.EditMessage(chat, msg, text, [][][2]string{{{"🔓 Открыть доступ", "c:remote_open"}}, {{"◀️ Назад", "m:🔓 Удалённый доступ"}, {"🏠 Меню", "nm:"}}})
}
