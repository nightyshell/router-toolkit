package tgbot

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// admShortName — ник, иначе имя (до 12 символов), иначе ID.
func admShortName(name, user string, id int64) string {
	if user != "" {
		return "@" + user
	}
	if name != "" {
		return truncRunes(strings.Fields(name)[0], 12)
	}
	return strconv.FormatInt(id, 10)
}

func admStatusShort(a adminRec, now int64, trusted bool) string {
	switch {
	case a.Exp:
		return "⌛ срок истёк"
	case a.Off:
		return "⏸"
	case a.Until == 0:
		return "✅ бессрочно"
	case !trusted:
		return "⏳ до " + time.Unix(a.Until, 0).Local().Format("02.01 15:04")
	}
	return "✅ " + admRemain(a.Until-now)
}

func (b *Bot) admFind(id int64) (adminRec, bool) {
	b.amu.Lock()
	defer b.amu.Unlock()
	if i := b.admFindLocked(id); i >= 0 {
		return b.admins[i], true
	}
	return adminRec{}, false
}

// admDetail — экран одного администратора.
func (b *Bot) admDetail(ctx context.Context, chat, msg, id int64, note string) {
	a, ok := b.admFind(id)
	if !ok {
		b.admScreen(ctx, chat, msg, "Не найден.")
		return
	}
	_, now, trusted := b.admSnapshot()
	var t strings.Builder
	if note != "" {
		t.WriteString(note + "\n\n")
	}
	nick := "—"
	if a.User != "" {
		nick = "@" + a.User
	}
	name := a.Name
	if name == "" {
		name = "без имени"
	}
	st := ""
	switch {
	case a.Exp:
		st = "⌛ срок истёк, ⏸ приостановлен"
	case a.Off:
		st = "⏸ приостановлен"
	case a.Until == 0:
		st = "✅ активен, бессрочно"
	case !trusted:
		st = "⏳ активен до " + time.Unix(a.Until, 0).Local().Format("02.01 15:04") + " (часы роутера ещё не точны)"
	default:
		st = "✅ активен, осталось " + admRemain(a.Until-now)
	}
	t.WriteString("👤 <b>Администратор</b>\n\nИмя: " + htmlEsc(name) + "\nНик: " + htmlEsc(nick) + "\nID: " + strconv.FormatInt(a.ID, 10) + "\nСтатус: " + st)
	if a.Until > 0 && !a.Off {
		t.WriteString("\nДо: " + time.Unix(a.Until, 0).Local().Format("02.01.2006 15:04"))
	}
	var rows [][]button
	sid := strconv.FormatInt(id, 10)
	if b.isTrueOwner(chat) {
		if a.Off {
			rows = append(rows, []button{{"▶️ Возобновить", "w:ado:" + sid}})
		} else {
			rows = append(rows, []button{{"⏸ Приостановить", "w:ads:" + sid}})
		}
		rows = append(rows, []button{{"⏳ Изменить срок", "w:atd:" + sid}}, []button{{"🗑 Удалить", "w:add:" + sid}})
	} else {
		t.WriteString("\n\n<i>Изменять список может только владелец бота.</i>")
	}
	rows = append(rows, []button{{"◀️ Назад", "w:adm:"}})
	b.showMode(ctx, chat, msg, t.String(), rows, true)
}

func (b *Bot) admReqDetail(ctx context.Context, chat, msg, id int64) {
	b.amu.Lock()
	var cp *accessReq
	for i := range b.reqs {
		if b.reqs[i].ID == id && !b.reqs[i].Ignored {
			c := b.reqs[i]
			cp = &c
		}
	}
	b.amu.Unlock()
	if cp == nil {
		b.admScreen(ctx, chat, msg, "Этот запрос уже неактуален.")
		return
	}
	sid := strconv.FormatInt(id, 10)
	b.showMode(ctx, chat, msg, "🙋 <b>Запрос доступа</b>\n\n"+reqLabel(*cp), [][]button{
		{{"👑 Сделать администратором", "w:adq:" + sid}},
		{{"🚫 Отклонить", "w:adi:" + sid}},
		{{"◀️ Назад", "w:adm:"}},
	}, true)
}

func (b *Bot) admInviteDetail(ctx context.Context, chat, msg int64, code string) {
	b.amu.Lock()
	var inv *adminInvite
	now, trusted := b.admNowLocked()
	for i := range b.invites {
		if b.invites[i].Code == code && (b.invites[i].PendID != 0 || inviteActive(b.invites[i], now, trusted)) {
			c := b.invites[i]
			inv = &c
		}
	}
	b.amu.Unlock()
	if inv == nil {
		b.admScreen(ctx, chat, msg, "Это приглашение уже не действует.")
		return
	}
	d, _ := admDuration(inv.Dur)
	text := "✉️ <b>Приглашение</b>\n\nСрок доступа: " + htmlEsc(d.Label) + "\nДействует до: " + time.Unix(inv.Expires, 0).Local().Format("02.01 15:04")
	if inv.PendID != 0 {
		text += "\nОткрыл: " + htmlEsc(admShortName(inv.PendNm, inv.PendUsr, inv.PendID)) + ", ждёт вашего решения."
	} else {
		text += "\nЕщё не использовано."
	}
	rows := [][]button{}
	if inv.PendID != 0 {
		rows = append(rows, []button{{"✅ Да", "w:aik:" + code}}, []button{{"❌ Нет", "w:ain:" + code}})
	} else {
		rows = append(rows, []button{{"❌ Отменить приглашение", "w:aix:" + code}})
	}
	rows = append(rows, []button{{"◀️ Назад", "w:adm:"}})
	b.showMode(ctx, chat, msg, text, rows, true)
}

// admPendingInvite — приглашение, которое открыл этот человек и которое ждёт решения владельца.
func (b *Bot) admPendingInvite(id int64) (adminInvite, bool) {
	b.amu.Lock()
	defer b.amu.Unlock()
	for _, v := range b.invites {
		if v.PendID == id && id != 0 {
			return v, true
		}
	}
	return adminInvite{}, false
}
