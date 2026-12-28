package tgbot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/safe"
)

// Приглашение администратора по ссылке: https://t.me/<бот>?start=adm_<код>.
// Хранится в bot.admins (поле invites): одна запись при создании, одна при использовании или отмене.

const (
	inviteTTL    = 24 * time.Hour
	inviteMax    = 5
	inviteLen    = 20
	inviteAlpha  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	invitePrefix = "adm_"
	inviteShare  = "Приглашение стать администратором бота роутера. Откройте ссылку и нажмите «Старт»."
	inviteBadGap = 10 * time.Minute
)

type adminInvite struct {
	Code    string `json:"code"`
	Dur     string `json:"dur"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
	Used    bool   `json:"used,omitempty"`
	PendID  int64  `json:"pid,omitempty"`
	PendNm  string `json:"pname,omitempty"`
	PendUsr string `json:"puser,omitempty"`
}

func inviteCode() string {
	var sb strings.Builder
	buf := make([]byte, 1)
	for sb.Len() < inviteLen {
		if _, err := rand.Read(buf); err != nil {
			panic("приглашения: нет случайных данных")
		}
		if int(buf[0]) >= 256-256%len(inviteAlpha) {
			continue
		}
		sb.WriteByte(inviteAlpha[int(buf[0])%len(inviteAlpha)])
	}
	return sb.String()
}

func inviteActive(v adminInvite, now int64, trusted bool) bool {
	if v.Used {
		return false
	}
	return !trusted || now < v.Expires
}

func (b *Bot) admSaveInvitesLocked() error {
	if b.Env == nil || b.Env.Cfg == nil {
		return nil
	}
	data, err := json.Marshal(adminFile{List: b.admins, Invites: b.invites})
	if err != nil {
		return err
	}
	v := string(data)
	if len(b.admins) == 0 && len(b.invites) == 0 {
		v = ""
	}
	return b.Env.Cfg.Update(map[string]string{"bot.admins": v})
}

func (b *Bot) inviteActiveCountLocked(now int64, trusted bool) int {
	n := 0
	for _, v := range b.invites {
		if inviteActive(v, now, trusted) {
			n++
		}
	}
	return n
}

func (b *Bot) admInviteAsk(ctx context.Context, chat, msg int64) {
	rows := [][]button{{{"Бессрочно", "w:ait:0"}}}
	var row []button
	for _, d := range admDurations[1:] {
		row = append(row, button{d.Label, "w:ait:" + d.Code})
		if len(row) == 3 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []button{{"✖️ Отмена", "w:adm:"}})
	b.showMode(ctx, chat, msg, "🔗 <b>Пригласить по ссылке</b>\n\nВыберите, на какой срок дать доступ. Потом бот сделает одноразовую ссылку, её можно отправить нужному человеку.", rows, true)
}

func (b *Bot) admInviteCreate(ctx context.Context, chat, msg int64, dur string) {
	d, ok := admDuration(dur)
	if !ok {
		b.admScreen(ctx, chat, msg, "Выбор устарел.")
		return
	}
	user := b.username(ctx)
	if user == "" {
		b.admScreen(ctx, chat, msg, "❌ Не удалось узнать имя бота. Попробуйте позже.")
		return
	}
	b.amu.Lock()
	now, trusted := b.admNowLocked()
	if !trusted {
		b.amu.Unlock()
		b.admScreen(ctx, chat, msg, "❌ Часы роутера сейчас не точны (ещё не синхронизированы), поэтому приглашение создать нельзя. Повторите позже.")
		return
	}
	keep := b.invites[:0]
	for _, v := range b.invites {
		if v.PendID != 0 || inviteActive(v, now, trusted) || now-v.Expires < 7*24*3600 {
			keep = append(keep, v)
		}
	}
	b.invites = keep
	if b.inviteActiveCountLocked(now, trusted) >= inviteMax {
		b.amu.Unlock()
		b.admScreen(ctx, chat, msg, fmt.Sprintf("❌ Уже есть %d действующих приглашений. Отмените лишнее или дождитесь, пока они будут использованы.", inviteMax))
		return
	}
	inv := adminInvite{Code: inviteCode(), Dur: d.Code, Created: now, Expires: now + int64(inviteTTL/time.Second)}
	b.invites = append(b.invites, inv)
	err := b.admSaveInvitesLocked()
	if err != nil {
		b.invites = b.invites[:len(b.invites)-1]
	}
	b.amu.Unlock()
	if err != nil {
		b.admScreen(ctx, chat, msg, "❌ Не удалось сохранить приглашение.")
		return
	}
	link := "https://t.me/" + user + "?start=" + invitePrefix + inv.Code
	share := "https://t.me/share/url?url=" + url.QueryEscape(link) + "&text=" + url.QueryEscape(inviteShare)
	text := "🔗 <b>Приглашение создано</b>\n\nСрок доступа: " + htmlEsc(d.Label) + "\nСсылка одноразовая и действует 24 часа:\n" + link +
		"\n\nНажмите «📤 Отправить приглашение» и выберите, кому его отправить. Когда человек откроет ссылку, вам придёт вопрос, добавлять ли его."
	b.showMode(ctx, chat, msg, text, [][]button{
		{{"📤 Отправить приглашение", "url:" + share}},
		{{"❌ Отменить приглашение", "w:aix:" + inv.Code}},
		{{"◀ К администраторам", "w:adm:"}},
	}, true)
}

func (b *Bot) admInviteCancel(ctx context.Context, chat, msg int64, code string) {
	b.amu.Lock()
	found := false
	for i := range b.invites {
		if b.invites[i].Code == code && !b.invites[i].Used {
			b.invites[i].Used = true
			found = true
		}
	}
	if found {
		_ = b.admSaveInvitesLocked()
	}
	b.amu.Unlock()
	if found {
		b.admScreen(ctx, chat, msg, "❌ Приглашение отменено.")
	} else {
		b.admScreen(ctx, chat, msg, "Это приглашение уже не действует.")
	}
}

func (b *Bot) inviteBadReply(ctx context.Context, chat int64, text string) {
	b.amu.Lock()
	if b.inviteBad == nil {
		b.inviteBad = map[int64]int64{}
	}
	up := b.uptimeFn()
	last, seen := b.inviteBad[chat]
	if seen && up-last < int64(inviteBadGap/time.Second) {
		b.amu.Unlock()
		return
	}
	b.inviteBad[chat] = up
	b.amu.Unlock()
	if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text}}, nil); err != nil {
		log.Printf("tg sendMessage (приглашения): %v", err)
	}
}

// admInviteStart — «/start adm_<код>». true — обработано здесь.
func (b *Bot) admInviteStart(ctx context.Context, m *message) bool {
	f := strings.Fields(m.Text)
	if len(f) < 2 || !strings.HasPrefix(f[0], "/start") || !strings.HasPrefix(f[1], invitePrefix) {
		return false
	}
	if m.From.ID == 0 || m.From.IsBot || m.Chat.ID != m.From.ID {
		return true
	}
	code := strings.TrimPrefix(f[1], invitePrefix)
	chat := m.Chat.ID
	bad := "Ссылка-приглашение недействительна, уже использована или устарела. Попросите владельца бота прислать новую."
	if b.allowed(m.From.ID) {
		// лишнего сообщения не шлём: просто открываем или обновляем меню
		b.deleteMsg(ctx, chat, m.MessageID)
		if p := b.panelOf(chat); p > 0 {
			b.setRoute(chat, "menu")
			b.mainMenu(ctx, chat, p)
		} else {
			b.liveMenu(ctx, chat, "")
		}
		return true
	}
	b.amu.Lock()
	now, trusted := b.admNowLocked()
	idx := -1
	for i := range b.invites {
		if b.invites[i].Code == code {
			idx = i
		}
	}
	if idx < 0 || !inviteActive(b.invites[idx], now, trusted) {
		b.amu.Unlock()
		b.inviteBadReply(ctx, chat, bad)
		return true
	}
	if !trusted {
		b.amu.Unlock()
		b.inviteBadReply(ctx, chat, "Сейчас нельзя проверить приглашение: часы роутера ещё не точны. Попробуйте позже.")
		return true
	}
	v := &b.invites[idx]
	v.Used = true
	v.PendID = m.From.ID
	v.PendNm = strings.TrimSpace(m.From.FirstName + " " + m.From.LastName)
	v.PendUsr = m.From.Username
	inv := *v
	err := b.admSaveInvitesLocked()
	b.amu.Unlock()
	if err != nil {
		b.inviteBadReply(ctx, chat, "Не удалось принять приглашение. Попробуйте позже.")
		return true
	}
	_ = b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {"Приглашение получено, ждём подтверждения владельца."}}, nil)
	if o := b.ownerChat(); o != 0 {
		nick := "—"
		if inv.PendUsr != "" {
			nick = "@" + inv.PendUsr
		}
		name := inv.PendNm
		if name == "" {
			name = "без имени"
		}
		dl, _ := admDuration(inv.Dur)
		text := "Вы уверены, что хотите добавить этого человека администратором?\n\nИмя: " + name + "\nНик: " + nick + "\nID: " + strconv.FormatInt(inv.PendID, 10) + "\nСрок: " + dl.Label + "\n\nЧеловек открыл вашу ссылку-приглашение."
		if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(o, 10)}, "text": {text},
			"reply_markup": {markup([][]button{{{"✅ Да", "w:aik:" + inv.Code}}, {{"❌ Нет", "w:ain:" + inv.Code}}})}}, nil); err != nil {
			log.Printf("tg sendMessage (приглашения): %v", err)
		}
	}
	return true
}

func (b *Bot) admInviteDecide(ctx context.Context, chat, msg int64, code string, yes bool) {
	b.amu.Lock()
	idx := -1
	for i := range b.invites {
		if b.invites[i].Code == code && b.invites[i].PendID != 0 {
			idx = i
		}
	}
	if idx < 0 {
		b.amu.Unlock()
		b.admInviteResult(ctx, chat, msg, "Это приглашение уже обработано.")
		return
	}
	inv := b.invites[idx]
	b.invites[idx].PendID, b.invites[idx].PendNm, b.invites[idx].PendUsr = 0, "", ""
	_ = b.admSaveInvitesLocked()
	b.amu.Unlock()
	who := adminRec{ID: inv.PendID, Name: inv.PendNm, User: inv.PendUsr}
	if !yes {
		_ = b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(inv.PendID, 10)}, "text": {"Владелец не подтвердил приглашение. Доступ не выдан."}}, nil)
		b.admInviteResult(ctx, chat, msg, "❌ Отклонено: "+admShortName(who.Name, who.User, who.ID))
		return
	}
	d, _ := admDuration(inv.Dur)
	a, err := b.admAdd(admCand{ID: inv.PendID, Name: inv.PendNm, User: inv.PendUsr}, d)
	if err != nil {
		b.admInviteResult(ctx, chat, msg, "❌ "+err.Error())
		return
	}
	b.admDropReq(a.ID)
	safe.Go("tgbot/admins-hello", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := b.sendPlain(ctx, a.ID, "👑 Владелец дал вам доступ администратора к боту этого роутера. Отправьте /start, чтобы открыть меню."); admUnreachable(err) {
			b.admTellOwnerUnreachable(ctx, a, true)
		}
	})
	term := "бессрочно"
	if a.Until > 0 {
		term = "до " + time.Unix(a.Until, 0).Local().Format("02.01.2006 15:04")
	}
	dl, _ := admDuration(inv.Dur)
	_ = term
	b.admInviteResult(ctx, chat, msg, "✅ "+admShortName(a.Name, a.User, a.ID)+" — администратор, "+dl.Label)
}

// admInviteResult — сообщение с подтверждением превращается в короткую строку без кнопок,
// а экран «Администраторы» обновляется на месте (без новых сообщений).
func (b *Bot) admInviteResult(ctx context.Context, chat, msg int64, line string) {
	p := b.panelOf(chat)
	if msg > 0 && p > 0 && msg != p {
		b.show(ctx, chat, msg, line, nil)
		b.admScreen(ctx, chat, p, "")
		return
	}
	if msg > 0 && msg != p {
		b.show(ctx, chat, msg, line, nil)
		return
	}
	b.admScreen(ctx, chat, msg, line)
}
