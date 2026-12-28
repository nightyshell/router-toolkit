package tgbot

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
)

// Вымышленные ID: 1001 — владелец, 2002 и 2003 — администраторы.
const (
	tOwner = int64(1001)
	tAdm   = int64(2002)
	tAdm2  = int64(2003)
	tBase  = int64(1798000000) // декабрь 2026
)

type admEnv struct {
	b    *Bot
	m    *mockTG
	wall atomic.Int64
	up   atomic.Int64
	path string
}

func newAdmEnv(t *testing.T, admins string) *admEnv {
	t.Helper()
	m := newMock(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "rtk.conf")
	cfg, _ := config.Load(path)
	if err := cfg.Update(map[string]string{"bot.allowed_users": "1001", "bot.owner_id": "1001", "bot.admins": admins}); err != nil {
		t.Fatal(err)
	}
	b := &Bot{Token: "T", Allowed: map[int64]bool{tOwner: true}, APIBase: m.srv.URL, Env: &core.Env{Cfg: cfg},
		hc: &http.Client{Timeout: 5 * time.Second}, KBNoticeDelay: -1, SecretTTL: -1}
	b.busy = map[int64]bool{}
	b.pending = map[string]chan string{}
	e := &admEnv{b: b, m: m, path: path}
	e.wall.Store(tBase)
	e.up.Store(1000)
	b.wallHook = func() int64 { return e.wall.Load() }
	b.upHook = func() int64 { return e.up.Load() }
	b.floorInit, b.floorFile = true, 0 // mtime файлов на машине сборки не должен влиять
	b.Hooks.IsBotOwner = func(chat int64) bool { return chat == tOwner }
	b.Hooks.OwnerChat = func() int64 { return tOwner }
	b.Hooks.DebugAllowed = func(chat int64) bool { return chat == tOwner || b.AdmActive(chat) }
	b.LoadAdmins()
	return e
}

func (e *admEnv) advance(sec int64) { e.wall.Add(sec); e.up.Add(sec) }

func msgFrom(from, chat int64, text string) update {
	u := update{Message: &message{MessageID: 5, From: tgUser{ID: from}, Text: text}}
	u.Message.Chat.ID = chat
	return u
}

func cbFrom(from, chat int64, data string) update {
	u := cb(chat, 50, data)
	u.Callback.From.ID = from
	return u
}

func (e *admEnv) saved(t *testing.T) []adminRec {
	t.Helper()
	cfg, err := config.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	var f adminFile
	if raw := cfg.Str("bot.admins", ""); raw != "" {
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			t.Fatalf("bot.admins: %v: %s", err, raw)
		}
	}
	return f.List
}

func TestAdminsAddByNickForwardContacts(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()

	// посторонний с ником пишет боту — запоминается только в памяти
	u := msgFrom(tAdm, tAdm, "/start")
	u.Message.From.Username = "fake_nick"
	u.Message.From.FirstName = "Fake"
	b.dispatch(ctx, u)
	if b.allowed(tAdm) {
		t.Fatal("посторонний не должен получить доступ")
	}

	// владелец: @ник
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adf:"))
	b.dispatch(ctx, msgFrom(tOwner, tOwner, "@fake_nick"))
	c, _ := e.m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "Вы уверены, что хотите добавить этого человека администратором?") || !strings.Contains(c.Form["text"], "@fake_nick") {
		t.Fatalf("нет подтверждения: %s", c.Form["text"])
	}
	if b.allowed(tAdm) {
		t.Fatal("до подтверждения и срока администратор не должен сохраняться")
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ady:"))
	c, _ = e.m.last("editMessageText")
	for _, w := range []string{"Бессрочно", "1 час", "3 часа", "6 часов", "12 часов", "1 день", "2 дня", "3 дня", "5 дней", "7 дней", "14 дней", "21 день", "30 дней", "2 месяца", "3 месяца", "6 месяцев", "9 месяцев", "1 год"} {
		if !strings.Contains(c.Form["reply_markup"], w) {
			t.Fatalf("нет кнопки срока %q: %s", w, c.Form["reply_markup"])
		}
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:1h"))
	if !b.allowed(tAdm) || !b.AdmActive(tAdm) {
		t.Fatal("администратор не получил доступ сразу")
	}
	l := e.saved(t)
	if len(l) != 1 || l[0].ID != tAdm || l[0].Until != tBase+3600 || l[0].User != "fake_nick" {
		t.Fatalf("сохранено: %+v", l)
	}

	// пересылка
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adf:"))
	f := msgFrom(tOwner, tOwner, "привет")
	f.Message.ForwardOrigin = &struct {
		Type       string  `json:"type"`
		SenderUser *tgUser `json:"sender_user"`
	}{Type: "user", SenderUser: &tgUser{ID: tAdm2, FirstName: "Second", Username: "second_fake"}}
	b.dispatch(ctx, f)
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ady:"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:0"))
	if !b.AdmActive(tAdm2) {
		t.Fatal("пересланное сообщение: администратор не добавлен")
	}

	// скрытая пересылка
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adf:"))
	h := msgFrom(tOwner, tOwner, "привет")
	h.Message.ForwardOrigin = &struct {
		Type       string  `json:"type"`
		SenderUser *tgUser `json:"sender_user"`
	}{Type: "hidden_user"}
	b.dispatch(ctx, h)
	c, _ = e.m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "конфиденциальности") {
		t.Fatalf("скрытая пересылка: %s", c.Form["text"])
	}

	// контакты
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	c, _ = e.m.last("sendMessage")
	found := false
	for _, s := range e.m.callsOf("sendMessage") {
		if strings.Contains(s.Form["reply_markup"], "request_users") {
			found = true
		}
	}
	if !found {
		t.Fatalf("нет кнопки request_users: %v", c.Form)
	}
	us := msgFrom(tOwner, tOwner, "")
	us.Message.UsersShared = &struct {
		RequestID int      `json:"request_id"`
		Users     []tgUser `json:"users"`
	}{RequestID: admReqID, Users: []tgUser{{ID: 3003, FirstName: "Third"}}}
	b.dispatch(ctx, us)
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ady:"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:7d"))
	if !b.AdmActive(3003) {
		t.Fatal("контакты: администратор не добавлен")
	}

	// отказы: владелец сам, бот, дубль
	b.admCandidate(ctx, tOwner, 0, admCand{ID: tOwner}, false)
	c, _ = e.m.last("sendMessage")
	if !strings.Contains(c.Form["text"], "владелец") {
		t.Fatalf("владелец: %s", c.Form["text"])
	}
	b.admCandidate(ctx, tOwner, 0, admCand{ID: 4004}, true)
	c, _ = e.m.last("sendMessage")
	if !strings.Contains(c.Form["text"], "Ботов") {
		t.Fatalf("бот: %s", c.Form["text"])
	}
	b.admCandidate(ctx, tOwner, 0, admCand{ID: tAdm2}, false)
	c, _ = e.m.last("sendMessage")
	if !strings.Contains(c.Form["text"], "уже администратор") {
		t.Fatalf("дубль: %s", c.Form["text"])
	}
}

func TestAdminsRightsSuspendRemove(t *testing.T) {
	e := newAdmEnv(t, `{"list":[{"id":2002,"user":"fake_nick"}]}`)
	b := e.b
	ctx := context.Background()
	if !b.allowed(tAdm) || !b.Hooks.DebugAllowed(tAdm) || b.isTrueOwner(tAdm) {
		t.Fatal("администратор должен быть допущен и обладать правами владельца, но не быть владельцем")
	}
	// администратор видит список без кнопок управления
	b.dispatch(ctx, cbFrom(tAdm, tAdm, "w:adm:"))
	c, _ := e.m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "fake_nick") || strings.Contains(c.Form["reply_markup"], "w:ads:") || strings.Contains(c.Form["reply_markup"], "w:adc:") {
		t.Fatalf("список для администратора: %v", c.Form)
	}
	// и не может закрыть доступ
	b.dispatch(ctx, cbFrom(tAdm, tAdm, "w:ads:2002"))
	if !b.allowed(tAdm) {
		t.Fatal("администратор смог управлять администраторами")
	}
	// владелец закрывает доступ — сразу
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ads:2002"))
	if b.allowed(tAdm) || b.AdmActive(tAdm) {
		t.Fatal("закрытый администратор должен быть как посторонний")
	}
	c, _ = e.m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "доступ закрыт") || !strings.Contains(c.Form["reply_markup"], "w:ado:2002") {
		t.Fatalf("после закрытия: %v", c.Form)
	}
	// снова открыть на 3 дня
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ado:2002"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:3d"))
	if !b.allowed(tAdm) {
		t.Fatal("доступ не открылся снова")
	}
	if l := e.saved(t); len(l) != 1 || l[0].Off || l[0].Until != tBase+3*86400 {
		t.Fatalf("сохранено: %+v", l)
	}
	// удалить с подтверждением
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:add:2002"))
	c, _ = e.m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:adr:2002") || !b.allowed(tAdm) {
		t.Fatalf("подтверждение удаления: %v", c.Form)
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adr:2002"))
	if b.allowed(tAdm) || len(e.saved(t)) != 0 {
		t.Fatal("удаление не подействовало")
	}
}

func TestAdminsExpiryAndClock(t *testing.T) {
	ctx := context.Background()
	_ = ctx
	// срок истёк, пока роутер был выключен: после загрузки сразу закрыт
	e := newAdmEnv(t, `{"list":[{"id":2002,"until":1798000600,"set":1798000000},{"id":2003,"set":1798000000}]}`)
	e.wall.Store(tBase + 7200)
	e.b.clkInit = false
	e.b.LoadAdmins()
	if e.b.allowed(tAdm) {
		t.Fatal("истёкший за время выключения администратор должен быть закрыт")
	}
	if !e.b.allowed(tAdm2) {
		t.Fatal("бессрочный администратор должен работать")
	}
	if l := e.saved(t); !l[0].Off || !l[0].Exp {
		t.Fatalf("истечение не сохранено: %+v", l)
	}

	// загрузка с часами в прошлом (год < 2025): срочный не допускается, но и не истекает; бессрочный работает
	e = newAdmEnv(t, `{"list":[{"id":2002,"until":1798003600,"set":1798000000},{"id":2003}]}`)
	e.wall.Store(1000)
	e.b.clkInit = false
	e.b.LoadAdmins()
	if e.b.allowed(tAdm) || !e.b.allowed(tAdm2) {
		t.Fatalf("часы не выставлены: срочный=%v бессрочный=%v", e.b.allowed(tAdm), e.b.allowed(tAdm2))
	}
	if l := e.saved(t); l[0].Off {
		t.Fatal("при невыставленных часах никого не отключаем насовсем")
	}
	// часы исправились, срок ещё не прошёл — доступ вернулся
	e.wall.Store(tBase + 60)
	e.up.Add(120)
	e.b.admRefresh()
	if !e.b.allowed(tAdm) {
		t.Fatal("после синхронизации часов срочный администратор должен получить доступ")
	}
	// часы исправились после окончания срока — закрыт
	e.wall.Store(tBase + 4000)
	e.b.admRefresh()
	if e.b.allowed(tAdm) {
		t.Fatal("после синхронизации истёкший срок должен закрыть доступ")
	}

	// загрузка с часами в прошлом, но год >= 2025: раньше времени изменения записи — не доверяем
	e = newAdmEnv(t, `{"list":[{"id":2002,"until":1798003600,"set":1798000000}]}`)
	e.wall.Store(tBase - 86400*30)
	e.b.clkInit = false
	e.b.LoadAdmins()
	if e.b.allowed(tAdm) {
		t.Fatal("часы раньше изменения записи: срочный администратор не должен допускаться")
	}

	// перевод часов назад во время работы не продлевает доступ
	e = newAdmEnv(t, `{"list":[{"id":2002,"until":1798003600,"set":1798000000}]}`)
	e.advance(1800)
	e.wall.Add(-86400 * 10) // часы ушли назад, монотонное время идёт
	e.advance(1801)
	e.b.admRefresh()
	if e.b.allowed(tAdm) {
		t.Fatal("перевод часов назад продлил доступ")
	}
}

func TestAdminsContactCardAndShared(t *testing.T) {
	e := newAdmEnv(t, "")
	b := e.b
	ctx := context.Background()

	// кнопка контактов: новое сообщение с reply-клавиатурой request_users и «❌ Отмена»
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	kb := ""
	for _, s := range e.m.callsOf("sendMessage") {
		if strings.Contains(s.Form["reply_markup"], "request_users") {
			kb = s.Form["reply_markup"]
		}
	}
	for _, w := range []string{`"request_id":71`, `"user_is_bot":false`, `"max_quantity":1`, `"request_name":true`, `"request_username":true`, `"resize_keyboard":true`, "❌ Отмена"} {
		if !strings.Contains(kb, w) {
			t.Fatalf("клавиатура без %s: %s", w, kb)
		}
	}

	// карточка контакта со скрепки
	c := msgFrom(tOwner, tOwner, "")
	c.Message.Contact = &struct {
		PhoneNumber string `json:"phone_number"`
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		UserID      int64  `json:"user_id"`
	}{FirstName: "Card", UserID: tAdm}
	b.dispatch(ctx, c)
	r, _ := e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Вы уверены") || !strings.Contains(r.Form["text"], "Card") {
		t.Fatalf("контакт: %s", r.Form["text"])
	}
	if len(e.saved(t)) != 0 {
		t.Fatal("сохранено до подтверждения")
	}
	// выбрать другого — ничего не сохранено
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adm:"))
	if len(e.saved(t)) != 0 {
		t.Fatal("сохранено после «выбрать другого»")
	}

	// контакт без аккаунта Telegram
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	c.Message.Contact.UserID = 0
	b.dispatch(ctx, c)
	r, _ = e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "нет привязанного аккаунта") {
		t.Fatalf("контакт без user_id: %s", r.Form["text"])
	}

	// непонятное сообщение в режиме добавления — бот отвечает
	b.dispatch(ctx, msgFrom(tOwner, tOwner, "???"))
	r, _ = e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Не понял") {
		t.Fatalf("непонятное сообщение: %s", r.Form["text"])
	}

	// старый формат user_shared
	u := msgFrom(tOwner, tOwner, "")
	u.Message.UserShared = &struct {
		RequestID int   `json:"request_id"`
		UserID    int64 `json:"user_id"`
	}{RequestID: admReqID, UserID: tAdm2}
	b.dispatch(ctx, u)
	r, _ = e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Вы уверены") {
		t.Fatalf("user_shared: %s", r.Form["text"])
	}
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:ady:"))
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adt:0"))
	if !b.AdmActive(tAdm2) || len(e.saved(t)) != 1 {
		t.Fatal("после подтверждения и срока администратор должен быть сохранён")
	}

	// users_shared
	b.dispatch(ctx, cbFrom(tOwner, tOwner, "w:adc:"))
	us := msgFrom(tOwner, tOwner, "")
	us.Message.UsersShared = &struct {
		RequestID int      `json:"request_id"`
		Users     []tgUser `json:"users"`
	}{RequestID: admReqID, Users: []tgUser{{ID: tAdm, FirstName: "Shared"}}}
	b.dispatch(ctx, us)
	r, _ = e.m.last("editMessageText")
	if !strings.Contains(r.Form["text"], "Вы уверены") || !strings.Contains(r.Form["text"], "Shared") {
		t.Fatalf("users_shared: %s", r.Form["text"])
	}
	if b.allowed(tAdm) {
		t.Fatal("сохранено до подтверждения")
	}
}
