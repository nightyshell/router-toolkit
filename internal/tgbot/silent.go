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
	return b.sendSilent(ctx, chat, text, nil, false)
}

// SendSilentHTML — как SendSilent, но текст в HTML и свои кнопки (ряды {подпись, callback}; "url:<адрес>" —
// кнопка-ссылка). Кнопка «🏠 Меню» добавляется последним рядом. При ошибке разметки уходит текст без тегов.
func (b *Bot) SendSilentHTML(ctx context.Context, chat int64, text string, buttons [][][2]string) (int64, error) {
	return b.sendSilent(ctx, chat, text, buttons, true)
}

func (b *Bot) sendSilent(ctx context.Context, chat int64, text string, buttons [][][2]string, asHTML bool) (int64, error) {
	rows := append(toRows(buttons), []button{{"🏠 Меню", "nm:"}})
	v := url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {prepText(text)},
		"reply_markup": {markup(rows)}, "disable_notification": {"true"},
		"link_preview_options": {`{"is_disabled":true}`}}
	if asHTML {
		v.Set("parse_mode", "HTML")
	}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	err := b.api(ctx, "sendMessage", v, &m)
	if err != nil && asHTML && isParseErr(err) {
		v.Del("parse_mode")
		v.Set("text", prepText(stripTags(text)))
		err = b.api(ctx, "sendMessage", v, &m)
	}
	if err != nil {
		return 0, err
	}
	b.markDetached(chat, m.MessageID)
	return m.MessageID, nil
}
