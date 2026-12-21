package tgbot

import (
	"context"
	"net/url"
	"strconv"
)

// SendSilent — отдельное тихое сообщение (disable_notification: телефон не звенит) с кнопкой «🏠 Меню».
// Для фоновых новостей, которые важно видеть, но не срочно (например, сменились адреса туннелей).
// Сообщение помечается отдельным: меню его не удаляет и не правит.
func (b *Bot) SendSilent(ctx context.Context, chat int64, text string) (int64, error) {
	rows := [][]button{{{"🏠 Меню", "nm:"}}}
	v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {prepText(text)},
		"reply_markup": {markup(rows)}, "disable_notification": {"true"},
		"link_preview_options": {`{"is_disabled":true}`}}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.api(ctx, "sendMessage", v, &m); err != nil {
		return 0, err
	}
	b.markDetached(chat, m.MessageID)
	return m.MessageID, nil
}
