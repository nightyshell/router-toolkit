package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/safe"
)

// Администраторы бота («⚙️ Управление» → «👤 Пользователи и доступ» → «👑 Администраторы»).
// Администратор может всё то же, что владелец, кроме управления администраторами (это право только владельца).
// Список хранится в rtk.conf, ключ bot.admins (JSON), запись только при изменении.
//
// Срок доступа. Until — абсолютное время окончания по стенным часам (unix, секунды), 0 — бессрочно.
// Поэтому срок переживает перезагрузку и идёт, пока роутер был выключен.
// Часы роутера после загрузки могут отставать, а потом скачком уйти вперёд (NTP). Правило доверия к часам:
//   - «сейчас» — admNow: наибольшее из показаний стенных часов, продолженное монотонным временем работы
//     роутера (/proc/uptime). Перевод часов назад не уменьшает admNow, поэтому не продлевает доступ;
//   - часам не доверяем, если год < 2025 (часы не выставлены) или admNow раньше «нижней границы»:
//     max(время создания/последнего изменения записей администраторов, mtime rtk.conf, mtime бинарника rtk);
//   - пока часам не доверяем, срок ни у кого не истекает (никого не отключаем насовсем), но администраторы
//     со сроком временно не пропускаются. Владелец и бессрочные администраторы работают как обычно;
//   - когда часы стали достоверными, срок проверяется как обычно: если он прошёл, пока роутер был выключен,
//     администратор сразу закрывается и владелец и он сам получают уведомление.
// Отдельных записей на флешку ради часов нет.

type adminRec struct {
	ID    int64  `json:"id"`
	Name  string `json:"name,omitempty"`
	User  string `json:"user,omitempty"`
	Until int64  `json:"until,omitempty"`
	Off   bool   `json:"off,omitempty"` // доступ закрыт владельцем или истёк срок
	Exp   bool   `json:"exp,omitempty"` // закрыт из-за окончания срока
	Set   int64  `json:"set,omitempty"` // когда запись создана или изменена (для проверки часов)
}

type adminFile struct {
	List    []adminRec    `json:"list"`
	Invites []adminInvite `json:"invites,omitempty"`
}

// admCand — человек, которого владелец выбрал, но ещё не назначил срок.
type admCand struct {
	ID       int64
	Name     string
	User     string
	Reenable bool
	Change   bool
}

type knownUser struct {
	id    int64
	name  string
	isBot bool
}

const (
	admReqID    = 71
	admContacts = "📇 Выбрать из контактов"
	admCancelKB = "❌ Отмена"
	knownMax    = 32
	clockMinOK  = 1735689600 // 2025-01-01 00:00 UTC: раньше часы считаются не выставленными
)

// admDur — срок доступа. Months — календарные месяцы (time.AddDate), не 30-дневные отрезки.
type admDur struct {
	Code   string
	Label  string
	D      time.Duration
	Months int
}

func (d admDur) timed() bool { return d.D > 0 || d.Months > 0 }

// until — момент окончания срока от now (0 — бессрочно).
func (d admDur) until(now int64) int64 {
	if d.Months > 0 {
		return time.Unix(now, 0).AddDate(0, d.Months, 0).Unix()
	}
	if d.D > 0 {
		return now + int64(d.D/time.Second)
	}
	return 0
}

var admDurations = []admDur{
	{Code: "0", Label: "Бессрочно"},
	{Code: "1h", Label: "1 час", D: time.Hour},
	{Code: "3h", Label: "3 часа", D: 3 * time.Hour},
	{Code: "6h", Label: "6 часов", D: 6 * time.Hour},
	{Code: "12h", Label: "12 часов", D: 12 * time.Hour},
	{Code: "1d", Label: "1 день", D: 24 * time.Hour},
	{Code: "2d", Label: "2 дня", D: 2 * 24 * time.Hour},
	{Code: "3d", Label: "3 дня", D: 3 * 24 * time.Hour},
	{Code: "5d", Label: "5 дней", D: 5 * 24 * time.Hour},
	{Code: "7d", Label: "7 дней", D: 7 * 24 * time.Hour},
	{Code: "14d", Label: "14 дней", D: 14 * 24 * time.Hour},
	{Code: "21d", Label: "21 день", D: 21 * 24 * time.Hour},
	{Code: "30d", Label: "30 дней", D: 30 * 24 * time.Hour},
	{Code: "2m", Label: "2 месяца", Months: 2},
	{Code: "3m", Label: "3 месяца", Months: 3},
	{Code: "6m", Label: "6 месяцев", Months: 6},
	{Code: "9m", Label: "9 месяцев", Months: 9},
	{Code: "1y", Label: "1 год", Months: 12},
}

func admDuration(code string) (admDur, bool) {
	for _, d := range admDurations {
		if d.Code == code {
			return d, true
		}
	}
	return admDur{}, false
}

// ---------- часы ----------

var monoStart = time.Now()

func uptimeSec() int64 {
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		f := strings.Fields(string(b))
		if len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				return int64(v)
			}
		}
	}
	return int64(time.Since(monoStart) / time.Second)
}

// admFloorLocked — нижняя граница достоверного времени (под b.amu).
func (b *Bot) admFloorLocked() int64 {
	if !b.floorInit {
		b.floorInit = true
		if b.Env != nil && b.Env.Cfg != nil {
			if fi, err := os.Stat(b.Env.Cfg.Path); err == nil {
				b.floorFile = fi.ModTime().Unix()
			}
		}
		if exe, err := os.Executable(); err == nil {
			if fi, err := os.Stat(exe); err == nil {
				b.floorFile = max(b.floorFile, fi.ModTime().Unix())
			}
		}
	}
	f := b.floorFile
	for _, a := range b.admins {
		f = max(f, a.Set)
	}
	return f
}

// admNowLocked — оценка текущего времени и доверие к ней (под b.amu).
func (b *Bot) admNowLocked() (int64, bool) {
	wall := b.wallNow()
	up := b.uptimeFn()
	if !b.clkInit {
		b.clkInit = true
		b.clkWall, b.clkUp = wall, up
	} else if d := up - b.clkUp; d >= 0 {
		b.clkWall += d
		b.clkUp = up
	}
	if wall > b.clkWall {
		b.clkWall = wall // часы ушли вперёд (в том числе перевод NTP) — принимаем
	}
	now := b.clkWall
	ok := wall >= clockMinOK && now >= clockMinOK && now >= b.admFloorLocked()
	return now, ok
}

func (b *Bot) wallNow() int64 {
	if b.wallHook != nil {
		return b.wallHook()
	}
	return time.Now().Unix()
}

func (b *Bot) uptimeFn() int64 {
	if b.upHook != nil {
		return b.upHook()
	}
	return uptimeSec()
}

// ---------- хранение ----------

// LoadAdmins читает bot.admins из конфига и применяет список (вызывать при запуске бота).
func (b *Bot) LoadAdmins() {
	b.amu.Lock()
	defer b.amu.Unlock()
	if b.Env == nil || b.Env.Cfg == nil {
		return
	}
	raw := strings.TrimSpace(b.Env.Cfg.Str("bot.admins", ""))
	if raw != "" {
		var f adminFile
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			log.Printf("администраторы: bot.admins не разобран, список пуст")
		} else {
			b.admins = f.List
			b.invites = f.Invites
		}
	}
	var expired []adminRec
	b.admApplyLocked(&expired)
	b.admPending = append(b.admPending, expired...)
	if len(b.admPending) > 0 {
		// уведомления — позже, когда бот уже на связи с Telegram
		time.AfterFunc(45*time.Second, func() { defer safe.Recover("tgbot/admins-pending"); b.admFlushPending() })
	}
}

func (b *Bot) admFlushPending() {
	b.amu.Lock()
	p := b.admPending
	b.admPending = nil
	b.amu.Unlock()
	b.admNotifyExpired(p)
}

func (b *Bot) admSaveLocked() error {
	if b.Env == nil || b.Env.Cfg == nil {
		return nil
	}
	v := ""
	if len(b.admins) > 0 || len(b.invites) > 0 {
		data, err := json.Marshal(adminFile{List: b.admins, Invites: b.invites})
		if err != nil {
			return err
		}
		v = string(data)
	}
	return b.Env.Cfg.Update(map[string]string{"bot.admins": v})
}

func (b *Bot) baseAllowed(id int64) bool {
	if b.Env != nil && b.Env.Cfg != nil {
		for _, s := range b.Env.Cfg.List("bot.allowed_users", nil) {
			if s == strconv.FormatInt(id, 10) {
				return true
			}
		}
		return false
	}
	return b.Allowed[id]
}

// admApplyLocked пересчитывает сроки и Allowed. Возвращает тех, у кого только что истёк срок.
func (b *Bot) admApplyLocked(expired *[]adminRec) {
	now, trusted := b.admNowLocked()
	changed := false
	for i := range b.admins {
		a := &b.admins[i]
		if !a.Off && a.Until > 0 && trusted && now >= a.Until {
			a.Off, a.Exp = true, true
			changed = true
			if expired != nil {
				*expired = append(*expired, *a)
			}
		}
	}
	if changed {
		if err := b.admSaveLocked(); err != nil {
			log.Printf("администраторы: не удалось сохранить окончание срока: %v", err)
		}
	}
	b.mu.Lock()
	if b.Allowed == nil {
		b.Allowed = map[int64]bool{}
	}
	for _, a := range b.admins {
		if a.Off { // закрыт или истёк: как посторонний, даже если есть в bot.allowed_users
			delete(b.Allowed, a.ID)
			continue
		}
		if a.Until > 0 && !trusted { // часам нельзя доверять: срочный доступ на паузе
			if !b.baseAllowed(a.ID) {
				delete(b.Allowed, a.ID)
			}
			continue
		}
		b.Allowed[a.ID] = true
	}
	b.mu.Unlock()
	b.admScheduleLocked(now, trusted)
}

// admScheduleLocked — один таймер на ближайшее окончание срока (или повтор, пока часам нельзя доверять).
func (b *Bot) admScheduleLocked(now int64, trusted bool) {
	if b.admTimer != nil {
		b.admTimer.Stop()
		b.admTimer = nil
	}
	var wait int64 = -1
	pending := false
	for _, a := range b.admins {
		if a.Off || a.Until == 0 {
			continue
		}
		pending = true
		if trusted {
			d := a.Until - now
			if d < 1 {
				d = 1
			}
			if wait < 0 || d < wait {
				wait = d
			}
		}
	}
	if pending && !trusted {
		wait = 60
	}
	if wait < 0 {
		return
	}
	b.admTimer = time.AfterFunc(time.Duration(wait)*time.Second+time.Second, func() {
		defer safe.Recover("tgbot/admins")
		b.admTick()
	})
}

func (b *Bot) admTick() {
	b.amu.Lock()
	var expired []adminRec
	b.admApplyLocked(&expired)
	b.amu.Unlock()
	b.admNotifyExpired(expired)
}

// admRefresh — ленивая проверка срока перед проверкой доступа.
func (b *Bot) admRefresh() {
	b.amu.Lock()
	if len(b.admins) == 0 {
		b.amu.Unlock()
		return
	}
	var expired []adminRec
	b.admApplyLocked(&expired)
	b.amu.Unlock()
	if len(expired) > 0 {
		safe.Go("tgbot/admins-notify", func() { b.admNotifyExpired(expired) })
	}
}

func (b *Bot) allowed(id int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Allowed[id]
}

func (b *Bot) allowedIDs() []int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]int64, 0, len(b.Allowed))
	for id := range b.Allowed {
		out = append(out, id)
	}
	return out
}

// ---------- роли ----------

// isTrueOwner — настоящий владелец (bot.owner_id). Только он управляет администраторами.
func (b *Bot) isTrueOwner(chat int64) bool {
	if b.Hooks.IsBotOwner != nil {
		return b.Hooks.IsBotOwner(chat)
	}
	return b.Hooks.DebugAllowed != nil && b.Hooks.DebugAllowed(chat)
}

func (b *Bot) ownerChat() int64 {
	if b.Hooks.OwnerChat != nil {
		return b.Hooks.OwnerChat()
	}
	return 0
}

func (b *Bot) admNotifyExpired(list []adminRec) {
	for _, a := range list {
		log.Printf("администраторы: истёк срок доступа администратора")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if o := b.ownerChat(); o != 0 {
			b.sendPlain(ctx, o, "⌛ У администратора "+admLabel(a)+" закончился срок доступа. Он остался в списке «👑 Администраторы», доступ можно открыть снова.")
		}
		if err := b.sendPlain(ctx, a.ID, "⌛ Срок вашего доступа администратора к боту роутера закончился. Владелец может открыть его снова."); admUnreachable(err) {
			b.admTellOwnerUnreachable(ctx, a, false)
		}
		cancel()
	}
}

// sendPlain отправляет уведомление с кнопкой «🏠 Меню» и запоминает его (только в памяти),
// чтобы потом превратить его в меню или удалить и не оставлять лишних сообщений.
func (b *Bot) sendPlain(ctx context.Context, chat int64, text string) error {
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text},
		"reply_markup": {markup([][]button{{{"🏠 Меню", "ng:"}}})}}, &m); err != nil {
		log.Printf("tg sendMessage (администраторы): %v", err)
		return err
	}
	if m.MessageID > 0 {
		st := b.state(chat)
		b.mu.Lock()
		st.greetMsg = append(st.greetMsg, m.MessageID)
		if len(st.greetMsg) > 5 {
			st.greetMsg = st.greetMsg[len(st.greetMsg)-5:]
		}
		b.mu.Unlock()
	}
	return nil
}

func admLabel(a adminRec) string {
	s := a.Name
	if a.User != "" {
		if s != "" {
			s += " (@" + a.User + ")"
		} else {
			s = "@" + a.User
		}
	}
	if s == "" {
		s = "без имени"
	}
	return htmlEsc(s) + ", ID " + strconv.FormatInt(a.ID, 10)
}

func admShort(a adminRec) string {
	switch {
	case a.User != "":
		return "@" + a.User
	case a.Name != "":
		return a.Name
	}
	return strconv.FormatInt(a.ID, 10)
}

func admRemain(sec int64) string {
	switch {
	case sec >= 86400:
		return fmt.Sprintf("%d д %d ч", sec/86400, sec%86400/3600)
	case sec >= 3600:
		return fmt.Sprintf("%d ч %d мин", sec/3600, sec%3600/60)
	case sec >= 60:
		return fmt.Sprintf("%d мин", sec/60)
	}
	return "меньше минуты"
}

// ---------- изменение списка (только владелец) ----------

func (b *Bot) admFindLocked(id int64) int {
	for i, a := range b.admins {
		if a.ID == id {
			return i
		}
	}
	return -1
}

// admAdd добавляет администратора (или снова открывает доступ уже добавленному) на срок d (пустой — бессрочно).
func (b *Bot) admAdd(c admCand, d admDur) (adminRec, error) {
	b.amu.Lock()
	defer b.amu.Unlock()
	now, trusted := b.admNowLocked()
	if d.timed() && !trusted {
		return adminRec{}, fmt.Errorf("часы роутера сейчас не точны (ещё не синхронизированы), поэтому срок задать нельзя. Выберите «Бессрочно» или повторите позже")
	}
	var until int64
	if d.timed() {
		until = d.until(now)
	}
	i := b.admFindLocked(c.ID)
	if i < 0 {
		b.admins = append(b.admins, adminRec{ID: c.ID})
		i = len(b.admins) - 1
	}
	a := &b.admins[i]
	if c.Name != "" {
		a.Name = c.Name
	}
	if c.User != "" {
		a.User = c.User
	}
	a.Until, a.Off, a.Exp = until, false, false
	if trusted || now >= clockMinOK {
		a.Set = now
	}
	if err := b.admSaveLocked(); err != nil {
		return adminRec{}, err
	}
	b.admApplyLocked(nil)
	return *a, nil
}

func (b *Bot) admSetOff(id int64) bool {
	b.amu.Lock()
	defer b.amu.Unlock()
	i := b.admFindLocked(id)
	if i < 0 {
		return false
	}
	b.admins[i].Off, b.admins[i].Exp = true, false
	if now, trusted := b.admNowLocked(); trusted || now >= clockMinOK {
		b.admins[i].Set = now
	}
	if err := b.admSaveLocked(); err != nil {
		log.Printf("администраторы: не удалось сохранить: %v", err)
	}
	b.admApplyLocked(nil)
	return true
}

func (b *Bot) admRemove(id int64) (adminRec, bool) {
	b.amu.Lock()
	defer b.amu.Unlock()
	i := b.admFindLocked(id)
	if i < 0 {
		return adminRec{}, false
	}
	a := b.admins[i]
	b.admins = append(b.admins[:i], b.admins[i+1:]...)
	if err := b.admSaveLocked(); err != nil {
		log.Printf("администраторы: не удалось сохранить: %v", err)
	}
	b.mu.Lock()
	if b.baseAllowed(id) && !b.isTrueOwner(id) {
		b.Allowed[id] = true
	} else if !b.isTrueOwner(id) {
		delete(b.Allowed, id)
	}
	b.mu.Unlock()
	b.admApplyLocked(nil)
	return a, true
}

func (b *Bot) admSnapshot() ([]adminRec, int64, bool) {
	b.amu.Lock()
	defer b.amu.Unlock()
	var expired []adminRec
	b.admApplyLocked(&expired)
	now, trusted := b.admNowLocked()
	out := append([]adminRec(nil), b.admins...)
	go func() {
		defer safe.Recover("tgbot/admins-notify")
		b.admNotifyExpired(expired)
	}()
	return out, now, trusted
}

// ---------- экраны ----------

func admBack() []button { return []button{{"◀ Назад", "m:" + menu.Access}} }

func (b *Bot) admDenied(ctx context.Context, chat, msg int64) bool {
	if b.isTrueOwner(chat) {
		return false
	}
	b.show(ctx, chat, msg, "👑 Управлять администраторами может только владелец бота.", [][]button{admBack()})
	return true
}

func (b *Bot) admScreen(ctx context.Context, chat, msg int64, note string) {
	owner := b.isTrueOwner(chat)
	if !owner && !b.isOwner(chat) {
		b.show(ctx, chat, msg, "👑 Список администраторов видят только владелец и администраторы бота.", [][]button{admBack()})
		return
	}
	b.admClearMode(ctx, chat)
	list, now, trusted := b.admSnapshot()
	var t strings.Builder
	if note != "" {
		t.WriteString(note + "\n\n")
	}
	t.WriteString("👑 <b>Администраторы</b>\nАдминистратор может делать всё то же, что владелец, но не может добавлять, приостанавливать и удалять администраторов.\n")
	var rows [][]button
	if len(list) == 0 {
		t.WriteString("\nАдминистраторов пока нет.")
	}
	for _, a := range list {
		id := strconv.FormatInt(a.ID, 10)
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
		fmt.Fprintf(&t, "\n• %s\n   %s", admLabel(a), st)
		rows = append(rows, []button{{"👤 " + admShortName(a.Name, a.User, a.ID) + " · " + admStatusShort(a, now, trusted), "w:adu:" + id}})
	}
	if owner {
		b.amu.Lock()
		reqs := append([]accessReq(nil), b.reqs...)
		invs := append([]adminInvite(nil), b.invites...)
		invNow, invTrusted := b.admNowLocked()
		b.amu.Unlock()
		pending := map[int64]bool{}
		n := 0
		for _, v := range invs {
			if v.PendID == 0 && !inviteActive(v, invNow, invTrusted) {
				continue
			}
			if n == 0 {
				t.WriteString("\n\n✉️ <b>Приглашения:</b>")
			}
			n++
			d, _ := admDuration(v.Dur)
			lbl := "✉️ Приглашение · " + d.Label + " · до " + time.Unix(v.Expires, 0).Local().Format("15:04")
			if v.PendID != 0 {
				pending[v.PendID] = true
				lbl = "✉️ " + admShortName(v.PendNm, v.PendUsr, v.PendID) + " · ждёт решения"
			}
			t.WriteString("\n• " + htmlEsc(strings.TrimPrefix(lbl, "✉️ ")))
			rows = append(rows, []button{{lbl, "w:aip:" + v.Code}})
		}
		n = 0
		for _, r := range reqs {
			if r.Ignored || pending[r.ID] {
				continue
			}
			if n == 0 {
				t.WriteString("\n\n🙋 <b>Запросы доступа:</b>")
			}
			n++
			t.WriteString("\n• " + reqLabel(r))
			rows = append(rows, []button{{"🙋 " + admShortName(r.Name, r.User, r.ID), "w:arq:" + strconv.FormatInt(r.ID, 10)}})
		}
		t.WriteString("\n\nСамый простой способ: «🔗 Пригласить по ссылке» — бот сделает одноразовую ссылку, отправьте её нужному человеку.\n\nДругие способы:\n🙋 попросить человека написать этому боту /start — вам придёт запрос с кнопкой «Сделать администратором»;\n📇 выбрать человека из контактов кнопкой внизу экрана;\n✉️ переслать сюда любое его сообщение;\n✏️ прислать его @ник — если он уже писал этому боту.")
		rows = append(rows, []button{{"🔗 Пригласить по ссылке", "w:aiv:"}}, []button{{"📇 Выбрать из контактов", "w:adc:"}}, []button{{"✉️ Переслать сообщение или ввести @ник", "w:adf:"}})
	} else {
		t.WriteString("\n\n<i>Изменять список может только владелец бота.</i>")
	}
	rows = append(rows, admBack())
	b.showMode(ctx, chat, msg, t.String(), rows, true)
}

// admClearMode снимает ожидание и клавиатуру выбора контакта.
func (b *Bot) admClearMode(ctx context.Context, chat int64) {
	st := b.state(chat)
	b.mu.Lock()
	kb := st.admKB
	st.admKB = false
	if st.await == "adm:" {
		st.await = ""
	}
	b.mu.Unlock()
	if kb {
		b.mu.Lock()
		id := st.admKBMsg
		st.admKBMsg = 0
		b.mu.Unlock()
		// удаляем само сообщение-подсказку, которое несло клавиатуру: лишнего сообщения не остаётся
		b.deleteMsg(ctx, chat, id)
		b.admRemoveKB(ctx, chat)
	}
}

func (b *Bot) admRemoveKB(ctx context.Context, chat int64) {
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {"⌨️"},
		"reply_markup": {`{"remove_keyboard":true}`}, "disable_notification": {"true"}}, &m); err == nil && m.MessageID > 0 {
		b.deleteMsg(ctx, chat, m.MessageID)
	}
}

func (b *Bot) admContactsStart(ctx context.Context, chat, msg int64) {
	st := b.state(chat)
	b.admClearMode(ctx, chat) // убрать подсказку от прошлого нажатия
	b.mu.Lock()
	st.await = "adm:"
	st.admKB = true
	st.admCand = nil
	b.mu.Unlock()
	kb := fmt.Sprintf(`{"keyboard":[[{"text":%q,"request_users":{"request_id":%d,"user_is_bot":false,"max_quantity":1,"request_name":true,"request_username":true}}],[{"text":%q}]],"resize_keyboard":true,"one_time_keyboard":true}`,
		admContacts, admReqID, admCancelKB)
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)},
		"text":         {"📇 Нажмите кнопку «Выбрать из контактов» внизу экрана и выберите человека.\n\nЕсли такой кнопки внизу не видно (так бывает в Telegram на компьютере), отправьте контакт человека через скрепку → «Контакт». Можно также переслать его сообщение или прислать @ник."},
		"reply_markup": {kb}}, &m); err != nil {
		log.Printf("tg sendMessage (выбор контакта): %v", err)
	}
	b.mu.Lock()
	st.admKBMsg = m.MessageID
	b.mu.Unlock()
	b.show(ctx, chat, msg, "📇 Выберите человека кнопкой «Выбрать из контактов» внизу экрана.\n\nЕсли кнопки внизу нет, отправьте его контакт через скрепку → «Контакт», перешлите его сообщение или пришлите @ник.",
		[][]button{{{"✖️ Отмена", "w:adm:"}}})
}

func (b *Bot) admForwardStart(ctx context.Context, chat, msg int64) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = "adm:"
	st.admCand = nil
	b.mu.Unlock()
	b.show(ctx, chat, msg, "✉️ Перешлите сюда любое сообщение человека, которого хотите сделать администратором,\nили пришлите его @ник (например, @username).\n\nПо @нику бот найдёт человека, только если тот уже писал этому боту. Если не найдёт — выберите его из контактов или перешлите его сообщение.",
		[][]button{{{"✖️ Отмена", "w:adm:"}}})
}

func (b *Bot) admAskDuration(ctx context.Context, chat, msg int64, c admCand) {
	b.admClearMode(ctx, chat)
	st := b.state(chat)
	b.mu.Lock()
	st.admCand = &c
	b.mu.Unlock()
	rows := [][]button{{{"Бессрочно", "w:adt:0"}}}
	var row []button
	for _, d := range admDurations[1:] {
		row = append(row, button{d.Label, "w:adt:" + d.Code})
		if len(row) == 3 {
			rows = append(rows, row)
			row = nil
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	rows = append(rows, []button{{"✖️ Отмена", "w:adm:"}})
	who := admLabel(adminRec{ID: c.ID, Name: c.Name, User: c.User})
	q := "На какой срок дать доступ администратора?"
	if c.Reenable {
		q = "На какой срок возобновить доступ?"
	}
	if c.Change {
		q = "Новый срок (считается от текущего момента):"
	}
	b.show(ctx, chat, msg, "👤 "+who+"\n\n"+q, rows)
}

// admCandidate проверяет кандидата и предлагает выбрать срок.
func (b *Bot) admCandidate(ctx context.Context, chat, msg int64, c admCand, isBot bool) {
	switch {
	case c.ID == 0:
		b.admScreen(ctx, chat, msg, "❌ Не удалось определить человека.")
		return
	case isBot:
		b.admScreen(ctx, chat, msg, "❌ Ботов нельзя сделать администраторами.")
		return
	case b.isTrueOwner(c.ID):
		b.admScreen(ctx, chat, msg, "ℹ️ Это владелец бота — он и так может всё.")
		return
	}
	b.amu.Lock()
	i := b.admFindLocked(c.ID)
	var ex adminRec
	if i >= 0 {
		ex = b.admins[i]
	}
	b.amu.Unlock()
	if i >= 0 && !ex.Off {
		b.admScreen(ctx, chat, msg, "ℹ️ "+admLabel(ex)+" уже администратор.")
		return
	}
	if i >= 0 {
		c.Reenable = true
		if c.Name == "" {
			c.Name = ex.Name
		}
		if c.User == "" {
			c.User = ex.User
		}
	}
	b.admConfirm(ctx, chat, msg, c)
}

// admConfirm — подтверждение выбранного человека до выбора срока и сохранения.
func (b *Bot) admConfirm(ctx context.Context, chat, msg int64, c admCand) {
	b.admClearMode(ctx, chat)
	st := b.state(chat)
	b.mu.Lock()
	st.admCand = &c
	b.mu.Unlock()
	var d strings.Builder
	if c.Name != "" {
		d.WriteString("\nИмя: " + htmlEsc(c.Name))
	}
	if c.User != "" {
		d.WriteString("\nНик: @" + htmlEsc(c.User))
	}
	d.WriteString("\nID: " + strconv.FormatInt(c.ID, 10))
	q := "Вы уверены, что хотите добавить этого человека администратором?"
	if c.Reenable {
		q = "Этот человек уже есть в списке, но его доступ приостановлен. Возобновить ему доступ администратора?"
	}
	b.showMode(ctx, chat, msg, q+"\n"+d.String(), [][]button{
		{{"✅ Да, выбрать срок", "w:ady:"}},
		{{"↩️ Выбрать другого", "w:adm:"}},
		{{"❌ Отмена", "w:adm:"}},
	}, true)
}

func (b *Bot) admStep(ctx context.Context, chat, msg int64, step, arg string) {
	if step == "adm" && !b.isTrueOwner(chat) && b.isOwner(chat) { // администратор: список только для чтения
		b.admScreen(ctx, chat, msg, "")
		return
	}
	if step == "adu" && !b.isTrueOwner(chat) && b.isOwner(chat) { // администратор: подробности без действий
		id, _ := strconv.ParseInt(arg, 10, 64)
		b.admDetail(ctx, chat, msg, id, "")
		return
	}
	if b.admDenied(ctx, chat, msg) {
		return
	}
	id, _ := strconv.ParseInt(arg, 10, 64)
	switch step {
	case "adu":
		b.admDetail(ctx, chat, msg, id, "")
	case "arq":
		b.admReqDetail(ctx, chat, msg, id)
	case "aip":
		b.admInviteDetail(ctx, chat, msg, arg)
	case "atd":
		a, ok := b.admFind(id)
		if !ok {
			b.admScreen(ctx, chat, msg, "Не найден.")
			return
		}
		st := b.state(chat)
		b.mu.Lock()
		st.admCand = &admCand{ID: a.ID, Name: a.Name, User: a.User, Change: true}
		b.mu.Unlock()
		b.admAskDuration(ctx, chat, msg, admCand{ID: a.ID, Name: a.Name, User: a.User, Change: true})
	case "adm":
		st := b.state(chat)
		b.mu.Lock()
		st.admCand = nil
		b.mu.Unlock()
		b.admScreen(ctx, chat, msg, "")
	case "adq", "adi":
		b.admReqStep(ctx, chat, msg, step, arg)
	case "ady":
		st := b.state(chat)
		b.mu.Lock()
		c := st.admCand
		b.mu.Unlock()
		if c == nil {
			b.admScreen(ctx, chat, msg, "Выбор устарел. Добавьте администратора ещё раз.")
			return
		}
		b.admAskDuration(ctx, chat, msg, *c)
	case "aiv":
		b.admInviteAsk(ctx, chat, msg)
	case "ait":
		b.admInviteCreate(ctx, chat, msg, arg)
	case "aix":
		b.admInviteCancel(ctx, chat, msg, arg)
	case "aik":
		b.admInviteDecide(ctx, chat, msg, arg, true)
	case "ain":
		b.admInviteDecide(ctx, chat, msg, arg, false)
	case "adc":
		b.admContactsStart(ctx, chat, msg)
	case "adf":
		b.admForwardStart(ctx, chat, msg)
	case "ads":
		note := "Не найден."
		if b.admSetOff(id) {
			note = "⏸ Доступ приостановлен. Администратор остался в списке, доступ можно возобновить."
		}
		b.admDetail(ctx, chat, msg, id, note)
	case "ado":
		b.amu.Lock()
		i := b.admFindLocked(id)
		var a adminRec
		if i >= 0 {
			a = b.admins[i]
		}
		b.amu.Unlock()
		if i < 0 {
			b.admScreen(ctx, chat, msg, "Не найден.")
			return
		}
		b.admAskDuration(ctx, chat, msg, admCand{ID: a.ID, Name: a.Name, User: a.User, Reenable: true})
	case "add":
		b.amu.Lock()
		i := b.admFindLocked(id)
		var a adminRec
		if i >= 0 {
			a = b.admins[i]
		}
		b.amu.Unlock()
		if i < 0 {
			b.admScreen(ctx, chat, msg, "Не найден.")
			return
		}
		b.show(ctx, chat, msg, "🗑 Удалить администратора "+admLabel(a)+" из списка? Он потеряет доступ к боту.",
			[][]button{{{"🗑 Да, удалить", "w:adr:" + arg}}, {{"✖️ Отмена", "w:adm:"}}})
	case "adr":
		note := "Не найден."
		if a, ok := b.admRemove(id); ok {
			note = "🗑 Администратор " + admLabel(a) + " удалён."
		}
		b.admScreen(ctx, chat, msg, note)
	case "adt":
		d, ok := admDuration(arg)
		st := b.state(chat)
		b.mu.Lock()
		c := st.admCand
		st.admCand = nil
		b.mu.Unlock()
		if !ok || c == nil {
			b.admScreen(ctx, chat, msg, "Выбор устарел. Добавьте администратора ещё раз.")
			return
		}
		a, err := b.admAdd(*c, d)
		b.admDropReq(c.ID)
		if err != nil {
			b.admScreen(ctx, chat, msg, "❌ "+err.Error())
			return
		}
		verb := "✅ Администратор добавлен: "
		if c.Reenable {
			verb = "▶️ Доступ возобновлён: "
		}
		if c.Change {
			verb = "⏳ Срок изменён: "
		}
		term := "бессрочно"
		if a.Until > 0 {
			term = "до " + time.Unix(a.Until, 0).Local().Format("02.01.2006 15:04")
		}
		if !c.Reenable && !c.Change {
			safe.Go("tgbot/admins-hello", func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				if err := b.sendPlain(ctx, a.ID, "👑 Владелец дал вам доступ администратора к боту этого роутера. Отправьте /start, чтобы открыть меню."); admUnreachable(err) {
					b.admTellOwnerUnreachable(ctx, a, true)
				}
			})
		}
		b.admScreen(ctx, chat, msg, verb+admLabel(a)+" — "+term+".")
	}
}

// ---------- входящие сообщения ----------

// uid — ID пользователя: у обычного User поле id, у SharedUser (users_shared) — user_id.
func (u tgUser) uid() int64 {
	if u.ID != 0 {
		return u.ID
	}
	return u.SharedID
}

func userName(u tgUser) string {
	return strings.TrimSpace(u.FirstName + " " + u.LastName)
}

// rememberUser запоминает @ник писавшего боту (в том числе постороннего) — только в памяти, не на флешке.
func (b *Bot) rememberUser(u tgUser) {
	if u.Username == "" || u.ID == 0 {
		return
	}
	k := strings.ToLower(u.Username)
	b.amu.Lock()
	defer b.amu.Unlock()
	if b.known == nil {
		b.known = map[string]knownUser{}
	}
	if _, ok := b.known[k]; !ok {
		b.knownOrd = append(b.knownOrd, k)
		if len(b.knownOrd) > knownMax {
			delete(b.known, b.knownOrd[0])
			b.knownOrd = b.knownOrd[1:]
		}
	}
	b.known[k] = knownUser{id: u.ID, name: userName(u), isBot: u.IsBot}
}

func (b *Bot) admAwaiting(chat int64) bool {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	return st.await == "adm:"
}

// admIncoming обрабатывает выбор контакта, пересланное сообщение и @ник в режиме добавления администратора.
// true — сообщение обработано здесь.
func (b *Bot) admIncoming(ctx context.Context, m *message) bool {
	chat := m.Chat.ID
	if m.UserShared != nil && m.UsersShared == nil {
		m.UsersShared = &struct {
			RequestID int      `json:"request_id"`
			Users     []tgUser `json:"users"`
		}{RequestID: m.UserShared.RequestID, Users: []tgUser{{ID: m.UserShared.UserID}}}
	}
	if m.UsersShared != nil && (m.UsersShared.RequestID == admReqID || b.admAwaiting(chat)) {
		b.deleteMsg(ctx, chat, m.MessageID)
		if !b.isTrueOwner(chat) {
			return true
		}
		if len(m.UsersShared.Users) == 0 {
			b.admScreen(ctx, chat, b.panelOf(chat), "❌ Никто не выбран.")
			return true
		}
		u := m.UsersShared.Users[0]
		b.admCandidate(ctx, chat, b.panelOf(chat), admCand{ID: u.uid(), Name: userName(u), User: u.Username}, u.IsBot)
		return true
	}
	if m.Contact != nil && b.admAwaiting(chat) && b.isTrueOwner(chat) {
		b.deleteMsg(ctx, chat, m.MessageID)
		c := m.Contact
		if c.UserID == 0 {
			b.show(ctx, chat, b.panelOf(chat), "❌ У этого контакта нет привязанного аккаунта Telegram, поэтому бот не может узнать, кто это.\n\nПопросите человека написать этому боту /start и пришлите его @ник, либо перешлите его сообщение.",
				[][]button{{{"✖️ Отмена", "w:adm:"}}})
			return true
		}
		name := strings.TrimSpace(c.FirstName + " " + c.LastName)
		b.admCandidate(ctx, chat, b.panelOf(chat), admCand{ID: c.UserID, Name: name}, false)
		return true
	}
	if !b.admAwaiting(chat) {
		return false
	}
	trim := strings.TrimSpace(m.Text)
	if isCommandText(trim) {
		b.admClearMode(ctx, chat)
		return false
	}
	if !b.isTrueOwner(chat) {
		b.admClearMode(ctx, chat)
		return false
	}
	panel := b.panelOf(chat)
	if trim == admCancelKB || trim == "✖️ Отмена" {
		b.deleteMsg(ctx, chat, m.MessageID)
		b.admScreen(ctx, chat, panel, "")
		return true
	}
	if trim == admContacts { // нажата кнопка выбора, но контакт не передан
		return true
	}
	fwd := m.ForwardFrom
	hidden := false
	if m.ForwardOrigin != nil {
		switch m.ForwardOrigin.Type {
		case "user":
			fwd = m.ForwardOrigin.SenderUser
		case "hidden_user":
			hidden = true
			fwd = nil
		default:
			b.deleteMsg(ctx, chat, m.MessageID)
			b.show(ctx, chat, panel, "❌ Это сообщение из канала или группы, а не от человека. Перешлите сообщение, которое человек написал сам, или выберите его из контактов.",
				[][]button{{{"✖️ Отмена", "w:adm:"}}})
			return true
		}
	}
	if hidden {
		b.deleteMsg(ctx, chat, m.MessageID)
		b.show(ctx, chat, panel, "❌ Этот человек запретил в настройках конфиденциальности показывать себя при пересылке, поэтому бот не может узнать, кто это.\n\nВыберите его кнопкой «📇 Выбрать из контактов» или попросите его написать этому боту /start и пришлите его @ник.",
			[][]button{{{"📇 Выбрать из контактов", "w:adc:"}}, {{"✖️ Отмена", "w:adm:"}}})
		return true
	}
	if fwd != nil {
		b.deleteMsg(ctx, chat, m.MessageID)
		b.admCandidate(ctx, chat, panel, admCand{ID: fwd.uid(), Name: userName(*fwd), User: fwd.Username}, fwd.IsBot)
		return true
	}
	if strings.HasPrefix(trim, "@") || admNickRe.MatchString(trim) {
		b.deleteMsg(ctx, chat, m.MessageID)
		b.admResolveNick(ctx, chat, panel, strings.TrimPrefix(trim, "@"))
		return true
	}
	// в режиме добавления бот не молчит: объясняем, что прислать
	b.deleteMsg(ctx, chat, m.MessageID)
	b.show(ctx, chat, panel, "❌ Не понял. Выберите человека кнопкой «Выбрать из контактов», отправьте его контакт через скрепку → «Контакт», перешлите его сообщение или пришлите @ник.",
		[][]button{{{"📇 Выбрать из контактов", "w:adc:"}}, {{"✖️ Отмена", "w:adm:"}}})
	return true
}

var admNickRe = regexpNick()

func regexpNick() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`) }

func (b *Bot) admResolveNick(ctx context.Context, chat, panel int64, nick string) {
	nick = strings.TrimSpace(nick)
	if !regexpNick().MatchString(nick) {
		b.show(ctx, chat, panel, "❌ Это не похоже на @ник. Пришлите ник вида @username, перешлите сообщение человека или выберите его из контактов.",
			[][]button{{{"✖️ Отмена", "w:adm:"}}})
		return
	}
	b.amu.Lock()
	k, ok := b.known[strings.ToLower(nick)]
	b.amu.Unlock()
	if ok {
		b.admCandidate(ctx, chat, panel, admCand{ID: k.id, Name: k.name, User: nick}, k.isBot)
		return
	}
	var c tgUser
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err := b.api(cctx, "getChat", url.Values{"chat_id": {"@" + nick}}, &c)
	cancel()
	if err != nil || c.ID == 0 {
		b.show(ctx, chat, panel, "❌ Не нашёл @"+htmlEsc(nick)+". По @нику бот узнаёт человека, только если тот уже открывал этого бота (нажимал «Старт»).\n\nПопросите его написать боту /start и пришлите ник ещё раз, либо выберите его из контактов или перешлите его сообщение.",
			[][]button{{{"📇 Выбрать из контактов", "w:adc:"}}, {{"✖️ Отмена", "w:adm:"}}})
		return
	}
	if c.Username == "" {
		c.Username = nick
	}
	b.admCandidate(ctx, chat, panel, admCand{ID: c.ID, Name: userName(c), User: c.Username}, c.IsBot || strings.HasSuffix(strings.ToLower(nick), "bot"))
}

// admActive — id сейчас действующий администратор (есть в списке, не закрыт, срок не истёк, часам можно доверять для срочного).
func (b *Bot) AdmActive(id int64) bool {
	b.amu.Lock()
	defer b.amu.Unlock()
	i := b.admFindLocked(id)
	if i < 0 {
		return false
	}
	a := b.admins[i]
	if a.Off {
		return false
	}
	now, trusted := b.admNowLocked()
	if a.Until > 0 && (!trusted || now >= a.Until) {
		return false
	}
	return true
}

// Privileged — владелец или действующий администратор.
func (b *Bot) Privileged(owner bool, chat int64) bool {
	return owner || b.AdmActive(chat)
}

// ---------- запросы доступа ----------
// Человек, которому бот не разрешён, пишет боту — владелец получает запрос с кнопкой «Сделать администратором».
// Запросы хранятся только в памяти (до ~20), на флешку не пишутся.

type accessReq struct {
	ID       int64
	Name     string
	User     string
	Replied  int64 // uptime последнего ответа этому человеку
	Notified bool
	Ignored  bool
}

const reqMax = 20

// admAccessRequest обрабатывает сообщение постороннего.
func (b *Bot) admAccessRequest(ctx context.Context, m *message) {
	u := m.From
	if u.ID == 0 || u.IsBot || m.Chat.ID != u.ID {
		return // только личные чаты людей
	}
	// команды /start и /menu постороннего удаляем, чтобы они не копились в чате
	if f := strings.Fields(m.Text); len(f) > 0 && (strings.HasPrefix(f[0], "/start") || strings.HasPrefix(f[0], "/menu")) {
		b.deleteMsg(ctx, m.Chat.ID, m.MessageID)
	}
	up := b.uptimeFn()
	b.amu.Lock()
	var r *accessReq
	for i := range b.reqs {
		if b.reqs[i].ID == u.ID {
			r = &b.reqs[i]
		}
	}
	if r == nil {
		if len(b.reqs) >= reqMax {
			b.reqs = b.reqs[1:]
		}
		b.reqs = append(b.reqs, accessReq{ID: u.ID})
		r = &b.reqs[len(b.reqs)-1]
	}
	r.Name, r.User = userName(u), u.Username
	reply := r.Replied == 0 || up-r.Replied >= 600
	if reply {
		r.Replied = up
		if r.Replied == 0 {
			r.Replied = 1
		}
	}
	notify := !r.Notified && !r.Ignored
	pend := false
	for _, v := range b.invites {
		if v.PendID == u.ID {
			pend = true
		}
	}
	if pend {
		notify = false
		reply = false
	}
	if notify {
		r.Notified = true
	}
	cp := *r
	b.amu.Unlock()
	if reply {
		_ = b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(u.ID, 10)},
			"text": {"🙋 Запрос отправлен владельцу бота. Если он разрешит, вы получите сообщение."}}, nil)
	}
	if notify {
		if o := b.ownerChat(); o != 0 {
			b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(o, 10)},
				"text":         {"🙋 " + reqLabel(cp) + " хочет доступ к боту."},
				"reply_markup": {markup([][]button{{{"👑 Сделать администратором", "w:adq:" + strconv.FormatInt(cp.ID, 10)}, {"🚫 Игнорировать", "w:adi:" + strconv.FormatInt(cp.ID, 10)}}})}}, nil)
		}
	}
}

func reqLabel(r accessReq) string {
	s := r.Name
	if r.User != "" {
		if s != "" {
			s += " (@" + r.User + ")"
		} else {
			s = "@" + r.User
		}
	}
	if s == "" {
		s = "без имени"
	}
	return htmlEsc(s) + ", ID " + strconv.FormatInt(r.ID, 10)
}

func (b *Bot) admReqStep(ctx context.Context, chat, msg int64, step, arg string) {
	if b.admDenied(ctx, chat, msg) {
		return
	}
	id, _ := strconv.ParseInt(arg, 10, 64)
	if step == "adq" {
		if inv, ok := b.admPendingInvite(id); ok {
			// человек уже открыл приглашение: срок выбран при создании, второй раз не спрашиваем
			b.admInviteDecide(ctx, chat, msg, inv.Code, true)
			return
		}
	}
	var found *accessReq
	b.amu.Lock()
	for i := range b.reqs {
		if b.reqs[i].ID == id {
			found = &b.reqs[i]
		}
	}
	var cp accessReq
	if found != nil {
		cp = *found
		if step == "adi" {
			found.Ignored = true
		}
	}
	b.amu.Unlock()
	if found == nil {
		b.admScreen(ctx, chat, msg, "Этот запрос уже неактуален (бот перезапускался). Попросите человека написать боту ещё раз.")
		return
	}
	if step == "adi" {
		b.admScreen(ctx, chat, msg, "🚫 Запрос от "+reqLabel(cp)+" пропущен.")
		return
	}
	b.admCandidate(ctx, chat, msg, admCand{ID: cp.ID, Name: cp.Name, User: cp.User}, false)
}

// admDropReq убирает запрос после добавления.
func (b *Bot) admDropReq(id int64) {
	b.amu.Lock()
	defer b.amu.Unlock()
	out := b.reqs[:0]
	for _, r := range b.reqs {
		if r.ID != id {
			out = append(out, r)
		}
	}
	b.reqs = out
}

// admLogKind — в режиме добавления администратора записывает вид входящего сообщения (без имён и ников).
func (b *Bot) admLogKind(m *message) {
	if !b.admAwaiting(m.Chat.ID) && m.UsersShared == nil && m.UserShared == nil && m.Contact == nil {
		return
	}
	var k []string
	if m.UsersShared != nil {
		k = append(k, "users_shared")
	}
	if m.UserShared != nil {
		k = append(k, "user_shared")
	}
	if m.Contact != nil {
		if m.Contact.UserID != 0 {
			k = append(k, "contact с user_id")
		} else {
			k = append(k, "contact без user_id")
		}
	}
	if m.ForwardOrigin != nil {
		k = append(k, "forward_origin="+m.ForwardOrigin.Type)
	} else if m.ForwardFrom != nil {
		k = append(k, "forward_from")
	}
	if len(k) == 0 {
		if strings.TrimSpace(m.Text) == "" {
			k = append(k, "без текста")
		} else {
			k = append(k, "текст")
		}
	}
	log.Printf("администраторы: в режиме добавления пришло сообщение: %s", strings.Join(k, ", "))
}

func reqShort(r accessReq) string {
	switch {
	case r.User != "":
		return "@" + r.User
	case r.Name != "":
		return r.Name
	}
	return strconv.FormatInt(r.ID, 10)
}

func (b *Bot) greetForget(chat, msg int64) {
	st := b.state(chat)
	b.mu.Lock()
	defer b.mu.Unlock()
	out := st.greetMsg[:0]
	for _, id := range st.greetMsg {
		if id != msg {
			out = append(out, id)
		}
	}
	st.greetMsg = out
}

// greetDrop удаляет запомненные уведомления администратору (при /start или открытии меню).
func (b *Bot) greetDrop(ctx context.Context, chat int64) {
	st := b.state(chat)
	b.mu.Lock()
	ids := st.greetMsg
	st.greetMsg = nil
	b.mu.Unlock()
	for _, id := range ids {
		if id != b.panelOf(chat) {
			b.deleteMsg(ctx, chat, id)
		}
	}
}

// admUnreachable — Telegram не даёт боту написать человеку: он ещё не запускал бота
// («chat not found», «bot can't initiate conversation») или заблокировал его («bot was blocked», 403).
func admUnreachable(err error) bool {
	var ae *apiError
	if err == nil || !errors.As(err, &ae) {
		return false
	}
	d := strings.ToLower(ae.desc)
	for _, k := range []string{"chat not found", "forbidden", "blocked", "can't initiate", "user is deactivated"} {
		if strings.Contains(d, k) {
			return true
		}
	}
	return false
}

// admTellOwnerUnreachable сообщает владельцу, что администратору не удалось написать.
func (b *Bot) admTellOwnerUnreachable(ctx context.Context, a adminRec, granted bool) {
	o := b.ownerChat()
	if o == 0 || o == a.ID {
		return
	}
	who := a.Name
	if who == "" && a.User != "" {
		who = "@" + a.User
	}
	if who == "" {
		who = "администратору (ID " + strconv.FormatInt(a.ID, 10) + ")"
	}
	text := "⚠️ Не удалось написать " + who + ": он ещё не запускал бота (или заблокировал его). "
	if granted {
		text += "Доступ уже выдан — перешлите ему ссылку"
	} else {
		text += "Сообщение об окончании срока доступа не доставлено. Перешлите ему ссылку"
	}
	if u := b.username(ctx); u != "" {
		text += ": https://t.me/" + u
	} else {
		text += " на этого бота и попросите нажать /start"
	}
	text += "."
	if err := b.api(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(o, 10)}, "text": {text}}, nil); err != nil {
		log.Printf("tg sendMessage (администраторы): %v", err)
	}
}
