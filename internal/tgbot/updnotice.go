package tgbot

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Уведомление об обновлении rtk: ОДНО отдельное сообщение на чат с кнопкой «✅ ОК». Пока пользователь не нажал
// «✅ ОК», следующее обновление правит то же сообщение (сообщения не копятся). В истории «🔔 Уведомления»
// запись одна (тема updateNoticeKey), она не показывается баннером над меню.

const (
	updateNoticeKey = "rtk-update"
	updateOKData    = "upd_ok"
)

// OnUpdateAck — пользователь нажал «✅ ОК» под уведомлением об обновлении (сохранить «прочитано»).
var updateAckHook func()

func SetUpdateAckHook(f func()) { updateAckHook = f }

func (b *Bot) recordUpdate(chat int64, text string, unread bool) {
	st := b.state(chat)
	b.mu.Lock()
	n := notice{key: updateNoticeKey, html: text, at: time.Now()}
	st.addFeed(n)
	if unread {
		if st.notes == nil {
			st.notes = map[string]notice{}
		}
		st.notes[updateNoticeKey] = n
	} else {
		delete(st.notes, updateNoticeKey)
	}
	b.mu.Unlock()
}

// RestoreUpdateNotice — после перезапуска вернуть последнее уведомление об обновлении в историю (без сообщений).
func (b *Bot) RestoreUpdateNotice(text string, unread bool) {
	if text == "" {
		return
	}
	for _, id := range b.allowedIDs() {
		b.recordUpdate(id, text, unread)
	}
}

func (b *Bot) editUpdate(ctx context.Context, chat, msg int64, text string, rows [][]button) bool {
	err := b.api(ctx, "editMessageText", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "message_id": {strconv.FormatInt(msg, 10)},
		"text": {prepText(text)}, "parse_mode": {"HTML"}, "reply_markup": {markup(rows)}}, nil)
	return err == nil || strings.Contains(err.Error(), "not modified")
}

// PostUpdateNotice показывает уведомление об обновлении во всех разрешённых чатах. prev — id ещё не
// подтверждённых («✅ ОК» не нажат) уведомлений по чатам: такое сообщение правится, а не шлётся новое.
// reuse — сообщение о ходе обновления (кнопка «Обновить»): в его чате уведомлением становится оно.
// Возвращает id активных уведомлений и ошибку, если не доставлено ни в один чат.
func (b *Bot) PostUpdateNotice(ctx context.Context, text string, prev map[int64]int64, reuseChat, reuseMsg int64) (map[int64]int64, error) {
	rows := [][]button{{{"✅ ОК", updateOKData}}}
	out := map[int64]int64{}
	var last error
	for _, id := range b.allowedIDs() {
		b.recordUpdate(id, text, true)
		p := prev[id]
		if id == reuseChat && reuseMsg > 0 {
			if b.editUpdate(ctx, id, reuseMsg, text, rows) {
				out[id] = reuseMsg
				if p > 0 && p != reuseMsg {
					b.deleteMsg(ctx, id, p)
				}
				continue
			}
			if p > 0 && b.editUpdate(ctx, id, p, text, rows) {
				out[id] = p
				continue
			}
			p = 0
		}
		if p > 0 && b.editUpdate(ctx, id, p, text, rows) {
			out[id] = p
			continue
		}
		mid := b.sendNewMode(ctx, id, text, rows, true)
		switch {
		case mid > 0:
			out[id] = mid
			if p := prev[id]; p > 0 && p != mid {
				b.deleteMsg(ctx, id, p) // старое не правится (удалено пользователем и т.п.) — не оставлять дубль
			}
		case mid == noID:
			out[id] = 0
		default:
			last = errors.New("уведомление об обновлении не доставлено")
		}
	}
	if len(out) == 0 && last != nil {
		return out, last
	}
	return out, nil
}

// updateOK — «✅ ОК»: убрать уведомление, отметить прочитанным, показать главное меню.
func (b *Bot) updateOK(ctx context.Context, chat, msg int64) {
	b.deleteMsg(ctx, chat, msg)
	st := b.state(chat)
	b.mu.Lock()
	delete(st.notes, updateNoticeKey)
	b.mu.Unlock()
	if updateAckHook != nil {
		updateAckHook()
	}
	b.liveMenu(ctx, chat, "")
}
