// Package setup: интерактивная первичная настройка `rtk setup` (чистая консоль, по-русски).
// Режим «свой бот у каждого пользователя»: токен бота пользователя хранится только на роутере,
// сервер-посредник не нужен. Владелец определяется по числовому Telegram ID (подтверждается
// одноразовым кодом); @username как идентификатор не используется — бот не может писать первым
// и ник можно сменить. Повторный запуск безопасен: уже сохранённое предлагается оставить.
package setup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/pairing"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"github.com/nightyshell/router-toolkit/internal/tgapi"
)

// Net — доступ к Telegram (цепочка маршрутов реализована в cmd/rtk поверх tgcheck/netx).
type Net interface {
	// Check выбирает первый рабочий маршрут до api.telegram.org; report — человеческий отчёт по пробам.
	Check(ctx context.Context) (ok bool, report string)
	// AddRoute проверяет доп. маршрут (iface:<имя>, socks5://..., http://...) и запоминает его при успехе.
	AddRoute(ctx context.Context, route string) (ok bool, report string)
	// Extras — маршруты, добавленные пользователем (пойдут в tg.proxies).
	Extras() []string
	Transport(token string) tgapi.Transport
}

type Setup struct {
	Cfg     *config.Config
	In      *bufio.Reader
	Out     io.Writer
	Secret  func() (s string, tty bool, err error) // ввод токена без эха
	Net     Net
	Svc     Service
	Version string

	Hostname  func(ctx context.Context) string              // имя из show/system, "" если нет
	Ready     func(since time.Time) (route string, ok bool) // демон записал «готов»
	Status    func(ctx context.Context) string              // тот же текст, что у /status в боте
	ReadyFile string

	TTL        time.Duration
	MaxFail    int
	PollSec    int           // long poll при привязке (cmd/rtk ставит 25; 0 = короткий опрос, для тестов)
	ReadyWait  time.Duration // сколько ждать «готов» от демона (по умолчанию 60 с)
	wasRunning bool
	ok         bool
}

// OnInterrupt вызывается при Ctrl-C во время скрытого ввода (вернуть демон до выхода).
var OnInterrupt func()

var (
	tokenRe  = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{25,}$`)
	errInput = errors.New("ввод закончился (EOF)")
)

func trimEOL(s string) string { return strings.TrimRight(s, "\r\n") }

func errIfEmptyEOF(line string, err error) error {
	if err != nil && line == "" {
		return errInput
	}
	return nil
}

func (s *Setup) p(f string, a ...any) { fmt.Fprintf(s.Out, f+"\n", a...) }

func (s *Setup) ask(q, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(s.Out, "%s [%s]: ", q, def)
	} else {
		fmt.Fprintf(s.Out, "%s: ", q)
	}
	line, err := s.In.ReadString('\n')
	if err != nil && line == "" {
		return "", errInput
	}
	line = textx.CleanLine(line)
	if line == "" {
		return def, nil
	}
	return line, nil
}

// parseYesNo: д/да/y/yes/н/нет/n/no в любом регистре и раскладке ввода (после нормализации).
// ok=false — не распознано.
func parseYesNo(a string) (yes bool, ok bool) {
	a = strings.ToLower(textx.CleanLine(a))
	a = strings.Trim(a, ".!,)")
	switch a {
	case "д", "да", "y", "yes", "1", "+", "ага":
		return true, true
	case "н", "нет", "n", "no", "0", "-":
		return false, true
	}
	return false, false
}

func (s *Setup) yesNo(q string, def bool) (bool, error) {
	d := "Д/н"
	if !def {
		d = "д/Н"
	}
	for i := 0; i < 5; i++ {
		a, err := s.ask(q+" ("+d+")", "")
		if err != nil {
			return false, err
		}
		if a == "" {
			return def, nil
		}
		if yes, ok := parseYesNo(a); ok {
			return yes, nil
		}
		s.p("Не понял ответ. Напишите «д» (да) или «н» (нет) и нажмите Enter.")
	}
	return def, errors.New("не удалось разобрать ответ")
}

func RandHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("нет случайных данных: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func CleanName(s string) string {
	var sb strings.Builder
	for _, r := range textx.CleanLine(s) {
		if r >= 0x20 && r != 0x7f && r != '#' {
			sb.WriteRune(r)
		}
	}
	out := sb.String()
	if rs := []rune(out); len(rs) > 40 {
		out = string(rs[:40])
	}
	return out
}

// Mask — токен для вывода: только числовой id бота.
func Mask(tok string) string {
	if i := strings.Index(tok, ":"); i > 0 {
		return tok[:i] + ":****"
	}
	return "****"
}

// Run — интерактивная настройка.
func (s *Setup) Run(ctx context.Context) (err error) {
	s.wasRunning = s.Svc.Running()
	defer func() {
		if err != nil {
			s.Cleanup(ctx)
		}
	}()
	s.p("rtk setup (rtk %s) — первичная настройка Telegram-бота", s.Version)
	s.p("Режим: свой бот у каждого пользователя. Токен хранится только на этом роутере (%s, права 600).", s.Cfg.Path)
	s.p("Повторный запуск безопасен: сохранённые значения можно оставить.\n")

	if s.wasRunning {
		s.p("Демон rtk работает; на время настройки он будет остановлен (иначе два процесса опрашивают одного бота).")
		if err := s.Svc.Stop(ctx); err != nil {
			return err
		}
	}

	oldTok := s.Cfg.Str("bot.token", "")
	oldUser := s.Cfg.Str("bot.username", "")
	oldOwner, _ := strconv.ParseInt(s.Cfg.Str("bot.owner_id", ""), 10, 64)

	// --- шаг 1: бот ---
	keepTok := false
	if oldTok != "" {
		who := Mask(oldTok)
		if oldUser != "" {
			who = "@" + oldUser
		}
		keepTok, err = s.yesNo(fmt.Sprintf("Бот %s уже сохранён. Оставить его", who), true)
		if err != nil {
			return err
		}
	}
	if !keepTok {
		has, err := s.yesNo("Есть ли у вас Telegram-бот?", false)
		if err != nil {
			return err
		}
		if !has {
			s.instructions()
			if _, err := s.ask("Когда токен будет скопирован, нажмите Enter", ""); err != nil {
				return err
			}
		}
	}

	// --- шаг 2: доступ к Telegram ---
	if err := s.network(ctx); err != nil {
		return err
	}

	// --- шаг 3: токен + getMe ---
	tok := oldTok
	var bot tgapi.User
	if keepTok {
		bot, err = tgapi.GetMe(ctx, s.Net.Transport(tok))
		if err != nil {
			s.p("Сохранённый токен не прошёл проверку getMe: %v", err)
			keepTok = false
		}
	}
	if !keepTok {
		tok, bot, err = s.readToken(ctx)
		if err != nil {
			return err
		}
	}
	s.p("✅ Бот найден: @%s (id %d)", bot.Username, bot.ID)
	tr := s.Net.Transport(tok)

	// --- шаг 4: владелец ---
	owner := int64(0)
	keepOwner := false
	if keepTok && oldOwner != 0 && tok == oldTok {
		keepOwner, err = s.yesNo(fmt.Sprintf("Владелец уже привязан (Telegram ID %d). Оставить", oldOwner), true)
		if err != nil {
			return err
		}
		if keepOwner {
			owner = oldOwner
		}
	}
	if !keepOwner {
		expect, err := s.askOwnerID()
		if err != nil {
			return err
		}
		owner, err = s.pair(ctx, tr, bot, expect)
		if err != nil {
			return err
		}
	}

	// --- шаг 5: роутер ---
	rid := s.Cfg.Str("router.id", "")
	newRouter := rid == ""
	if newRouter {
		rid = RandHex(16) // 128 бит
	}
	def := s.Cfg.Str("router.name", "")
	if def == "" && s.Hostname != nil {
		def = CleanName(s.Hostname(ctx))
	}
	if def == "" {
		def = "router"
	}
	name, err := s.ask("Имя этого роутера (видно в боте; у одного владельца может быть несколько роутеров)", def)
	if err != nil {
		return err
	}
	name = CleanName(name)
	if name == "" {
		name = def
	}
	for {
		s.p("Имя роутера будет: «%s»", name)
		okName, err := s.yesNo("Верно?", true)
		if err != nil {
			return err
		}
		if okName {
			break
		}
		name, err = s.ask("Введите имя роутера заново", def)
		if err != nil {
			return err
		}
		name = CleanName(name)
		if name == "" {
			name = def
		}
	}

	// --- шаг 6: конфиг ---
	kv := map[string]string{
		"bot.token":         tok,
		"bot.username":      bot.Username,
		"bot.enabled":       "true",
		"bot.allowed_users": strconv.FormatInt(owner, 10),
		"bot.owner_id":      strconv.FormatInt(owner, 10),
		"router.id":         rid,
		"router.name":       name,
	}
	if oldOwner != 0 && owner != oldOwner {
		kv["bot.admins"] = "" // сменился владелец — прежние администраторы больше не действуют
	}
	if !s.Cfg.Has("router.secret") {
		kv["router.secret"] = RandHex(16) // резерв под режим общего бота + relay; сейчас не используется
	}
	if ex := s.Net.Extras(); len(ex) > 0 {
		cur := s.Cfg.List("tg.proxies", nil)
		seen := map[string]bool{}
		for _, c := range cur {
			seen[c] = true
		}
		for _, e := range ex {
			if !seen[e] {
				cur = append(cur, e)
			}
		}
		kv["tg.proxies"] = strings.Join(cur, ",")
	}
	if err := s.Cfg.Update(kv); err != nil {
		return fmt.Errorf("запись конфига: %w", err)
	}
	s.p("✅ Конфиг записан: %s (права 600). ID роутера: %s", s.Cfg.Path, rid)

	// --- шаг 7: демон ---
	if err := s.Svc.Enable(); err != nil {
		return fmt.Errorf("включение автозапуска S99rtk: %w", err)
	}
	since := time.Now()
	if err := s.Svc.Start(ctx); err != nil {
		return fmt.Errorf("запуск демона: %w", err)
	}
	s.ok = true
	s.p("✅ Демон rtk запущен (автозапуск S99rtk включён).")
	route, ready := s.waitReady(ctx, since)
	if ready {
		s.p("✅ Демон опрашивает Telegram через маршрут %s.", route)
	} else {
		s.p("⚠️ Демон запущен, но за %v не подтвердил соединение с Telegram. Проверьте: `rtk net tg`, `rtk bot run` (в переднем плане, видны ошибки).", s.readyWait())
	}

	// --- шаг 8: приветствие ---
	greet := fmt.Sprintf("👋 Роутер «%s» привязан к вам (ID роутера %s…, rtk %s).\n\n"+
		"Команды: /status — состояние, /menu — меню. Опасные действия всегда просят подтверждение кнопкой.",
		name, rid[:8], s.Version)
	if gerr := tgapi.SendMessage(ctx, tr, owner, greet); gerr != nil {
		s.p("⚠️ Приветствие не отправилось: %v", gerr)
	} else {
		s.p("✅ Приветствие отправлено владельцу (ID %d).", owner)
	}
	if s.Status != nil {
		s.p("\nСостояние (то же покажет /status в боте):\n%s", s.Status(ctx))
	}
	s.p("\nГотово. Проверьте в Telegram: отправьте боту @%s команду /status.", bot.Username)
	return nil
}

func (s *Setup) readyWait() time.Duration {
	if s.ReadyWait > 0 {
		return s.ReadyWait
	}
	return 60 * time.Second
}

func (s *Setup) waitReady(ctx context.Context, since time.Time) (string, bool) {
	if s.Ready == nil {
		return "", false
	}
	deadline := time.Now().Add(s.readyWait())
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if r, ok := s.Ready(since); ok {
			return r, true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", false
}

// Cleanup: если демон работал до setup и настройка не дошла до запуска — вернуть его.
func (s *Setup) Cleanup(ctx context.Context) {
	if s.wasRunning && !s.ok && !s.Svc.Running() {
		if err := s.Svc.Start(ctx); err == nil {
			s.p("Демон rtk, остановленный на время настройки, запущен снова (со старым конфигом).")
		} else {
			s.p("Демон rtk был остановлен на время настройки и не запущен снова: %v", err)
		}
	}
}

func (s *Setup) instructions() {
	s.p(`
Как создать бота (бесплатно, около минуты; официальная инструкция: https://core.telegram.org/bots#how-do-i-create-a-bot):
  1. В Telegram откройте https://t.me/BotFather (официальный бот создания ботов).
  2. Отправьте команду /newbot.
  3. Введите имя бота (любое, например «Мой роутер»).
  4. Введите username бота: латиница/цифры/_, обязательно оканчивается на «bot» (например my_home_router_bot).
  5. BotFather пришлёт токен вида 123456789:AA... — скопируйте его целиком.
Токен = пароль к боту: никому его не показывайте. Если он утёк — перевыпустите его в @BotFather (/mybots → ваш бот → API Token) и запустите rtk setup заново.
`)
}

func (s *Setup) network(ctx context.Context) error {
	for {
		s.p("Проверяю доступ к api.telegram.org…")
		ok, rep := s.Net.Check(ctx)
		if ok {
			s.p("✅ Доступ к Telegram есть. %s", rep)
			return nil
		}
		s.p("❌ Прямого доступа к api.telegram.org нет.\n%s", rep)
		s.p("Что можно сделать:")
		s.p("  1) Повторить проверку")
		s.p("  2) Указать маршрут вручную: iface:<имя> (интерфейс VPN/WARP), socks5://хост:порт или http://хост:порт")
		s.p("  0) Прервать (настроить обход и запустить rtk setup снова)")
		s.p("Автоматическая установка обходных утилит и WARP из rtk setup пока НЕ реализована. В работающем боте цепочка маршрутов")
		s.p("(другие интерфейсы, tg.proxies, tg.warp_iface) используется автоматически, но настроить её нужно заранее.")
		a, err := s.ask("Выбор", "1")
		if err != nil {
			return err
		}
		switch a {
		case "1":
		case "2":
			r, err := s.ask("Маршрут", "")
			if err != nil {
				return err
			}
			if r == "" {
				continue
			}
			ok, rep := s.Net.AddRoute(ctx, r)
			s.p("%s", rep)
			if ok {
				s.p("✅ Маршрут %s работает, будет сохранён в tg.proxies.", r)
				return nil
			}
		default:
			return errors.New("прервано: нет доступа к Telegram")
		}
	}
}

func (s *Setup) readToken(ctx context.Context) (string, tgapi.User, error) {
	for try := 0; try < 3; try++ {
		fmt.Fprint(s.Out, "Токен бота (ввод скрыт): ")
		tok, tty, err := s.Secret()
		if err != nil {
			return "", tgapi.User{}, err
		}
		if !tty {
			s.p("(ввод не из терминала — токен не скрыт)")
		}
		tok = strings.TrimSpace(tok)
		if !tokenRe.MatchString(tok) {
			s.p("Не похоже на токен (ожидается 123456789:AA…, без пробелов). Скопируйте его из сообщения @BotFather целиком.")
			continue
		}
		bot, err := tgapi.GetMe(ctx, s.Net.Transport(tok))
		if err != nil {
			s.p("Telegram не принял токен: %v", err)
			continue
		}
		if !bot.IsBot || bot.Username == "" {
			s.p("Это не токен бота.")
			continue
		}
		return tok, bot, nil
	}
	return "", tgapi.User{}, errors.New("токен не принят после 3 попыток")
}

func (s *Setup) askOwnerID() (int64, error) {
	s.p("\nTelegram ID владельца (число). Необязательно: Enter — пропустить, тогда владельцем станет тот, кто первым")
	s.p("пришлёт боту код привязки. Узнать свой ID можно у бота @userinfobot. Ник (@username) вводить нельзя:")
	s.p("бот не может написать первым, а ник можно сменить.")
	for try := 0; try < 5; try++ {
		a, err := s.ask("Telegram ID", "")
		if err != nil {
			return 0, err
		}
		if a == "" {
			return 0, nil
		}
		id, perr := strconv.ParseInt(a, 10, 64)
		if perr != nil || id <= 0 {
			s.p("Нужно положительное число (например 123456789). Ник не подходит.")
			continue
		}
		return id, nil
	}
	return 0, errors.New("ID не распознан")
}

// pair выдаёт одноразовый код и ждёт /start <код>. expect != 0 — принять только этот ID.
func (s *Setup) pair(ctx context.Context, tr tgapi.Transport, bot tgapi.User, expect int64) (int64, error) {
	for round := 1; round <= 3; round++ {
		p := pairing.New(expect, s.TTL, s.MaxFail)
		ttl := s.TTL
		if ttl <= 0 {
			ttl = pairing.DefaultTTL
		}
		s.p("\nПривязка владельца. Код действует %v, неверных попыток — не более %d.", ttl, p.Remaining())
		s.p("  Код:    %s", p.Code())
		s.p("  Ссылка: %s", p.Link(bot.Username))
		if expect != 0 {
			s.p("Принимается только аккаунт с ID %d. Откройте ссылку и нажмите «Запустить» (Start) либо отправьте боту: /start %s", expect, p.Code())
		} else {
			s.p("Откройте ссылку и нажмите «Запустить» (Start) либо отправьте боту: /start %s", p.Code())
			s.p("Владельцем станет первый приславший верный код.")
		}
		owner, res, err := s.waitPair(ctx, tr, p)
		if err != nil {
			return 0, err
		}
		if res == pairing.Bound {
			s.p("✅ Код принят. Владелец: Telegram ID %d.", owner)
			return owner, nil
		}
		s.p("❌ Привязка не выполнена (%s).", resName(res))
		if round == 3 {
			break
		}
		again, err := s.yesNo("Выдать новый код?", true)
		if err != nil {
			return 0, err
		}
		if !again {
			break
		}
	}
	return 0, errors.New("привязка владельца не выполнена; запустите rtk setup снова")
}

func resName(r pairing.Result) string {
	switch r {
	case pairing.Expired:
		return "код истёк"
	case pairing.Locked, pairing.WrongCode, pairing.WrongUser:
		return "исчерпаны попытки"
	}
	return r.String()
}

func (s *Setup) waitPair(ctx context.Context, tr tgapi.Transport, p *pairing.Pairing) (int64, pairing.Result, error) {
	var offset int64
	webhookAsked := false
	last := pairing.Ignored
	for ctx.Err() == nil {
		if p.Done() && p.OwnerID == 0 {
			if time.Now().After(p.Expires()) {
				return 0, pairing.Expired, nil
			}
			return 0, pairing.Locked, nil
		}
		poll := s.PollSec
		if rem := int(time.Until(p.Expires()).Seconds()) + 1; poll > rem {
			poll = rem
		}
		if poll > 25 {
			poll = 25
		}
		ups, err := tgapi.GetUpdates(ctx, tr, offset, poll)
		if err != nil {
			if errors.Is(err, tgapi.ErrConflict) {
				if webhookAsked {
					return 0, last, fmt.Errorf("%w; остановите другой процесс бота и повторите", err)
				}
				webhookAsked = true
				s.p("Telegram сообщает конфликт getUpdates: у бота включён webhook или бота уже опрашивает другой процесс.")
				ok, aerr := s.yesNo("Отключить webhook этого бота (deleteWebhook)? Если бот используется другим сервисом, он перестанет работать", false)
				if aerr != nil {
					return 0, last, aerr
				}
				if !ok {
					return 0, last, err
				}
				if derr := tgapi.DeleteWebhook(ctx, tr); derr != nil {
					return 0, last, derr
				}
				continue
			}
			s.p("getUpdates: %v (повторяю)", err)
			time.Sleep(2 * time.Second)
			continue
		}
		for _, u := range ups {
			offset = u.UpdateID + 1
			m := u.Message
			if m == nil {
				continue
			}
			res := p.Handle(m.From.ID, m.Chat.Type == "private", m.Text)
			if res != pairing.Ignored {
				s.p("  получен /start от Telegram ID %d: %s", m.From.ID, res)
				last = res
			}
			reply := map[pairing.Result]string{
				pairing.NeedCode:  "Отправьте /start <код> — код показан в консоли роутера (или откройте ссылку оттуда).",
				pairing.WrongCode: fmt.Sprintf("Неверный код. Осталось попыток: %d.", p.Remaining()),
				pairing.WrongUser: fmt.Sprintf("Этот код выдан для другого Telegram-аккаунта. Осталось попыток: %d.", p.Remaining()),
				pairing.Expired:   "Код истёк. Запустите rtk setup на роутере снова.",
				pairing.Locked:    "Код больше не действует.",
				pairing.Bound:     "✅ Код принят, роутер привязан к вашему аккаунту. Заканчиваю настройку…",
			}[res]
			if reply != "" {
				_ = tgapi.SendMessage(ctx, tr, m.Chat.ID, reply)
			}
			if res == pairing.Bound {
				// подтверждаем апдейты, чтобы демон не получил старый /start <код>
				_, _ = tgapi.GetUpdates(ctx, tr, offset, 0)
				return p.OwnerID, pairing.Bound, nil
			}
		}
		if len(ups) == 0 && poll == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return 0, last, ctx.Err()
}

// Reset стирает привязку и токен (с подтверждением) и останавливает демон.
func (s *Setup) Reset(ctx context.Context, assumeYes bool) error {
	s.p("rtk setup --reset: будут стёрты токен бота, привязка владельца, ID и имя роутера из %s;", s.Cfg.Path)
	s.p("бот отключится (bot.enabled = false), демон будет остановлен. Остальные настройки останутся.")
	if !assumeYes {
		a, err := s.ask("Для подтверждения введите слово reset", "")
		if err != nil {
			return err
		}
		if a != "reset" {
			return errors.New("отменено")
		}
	}
	if err := s.Svc.Stop(ctx); err != nil {
		return err
	}
	if err := s.Cfg.Update(map[string]string{
		"bot.token": "", "bot.username": "", "bot.enabled": "false", "bot.allowed_users": "", "bot.owner_id": "", "bot.admins": "",
		"router.id": "", "router.name": "", "router.secret": "",
	}); err != nil {
		return err
	}
	if s.ReadyFile != "" {
		os.Remove(s.ReadyFile)
	}
	s.p("✅ Сброшено. Токен остаётся действительным у Telegram: если бот больше не нужен или токен мог утечь, перевыпустите/удалите его в @BotFather (/mybots).")
	s.p("Новая настройка: rtk setup")
	return nil
}

// PrintStatus — `rtk setup --status`: только чтение, без сети.
func (s *Setup) PrintStatus(ctx context.Context) {
	tok := s.Cfg.Str("bot.token", "")
	if tok == "" {
		s.p("Бот: не настроен (выполните rtk setup)")
	} else {
		u := s.Cfg.Str("bot.username", "")
		if u != "" {
			u = "@" + u + ", "
		}
		s.p("Бот: %sтокен %s", u, Mask(tok))
	}
	s.p("Включён (bot.enabled): %v", s.Cfg.Bool("bot.enabled", false))
	if o := s.Cfg.Str("bot.owner_id", ""); o != "" {
		s.p("Владелец (Telegram ID): %s", o)
	} else {
		s.p("Владелец: не привязан")
	}
	s.p("Белый список (bot.allowed_users): %s", s.Cfg.Str("bot.allowed_users", "—"))
	if id := s.Cfg.Str("router.id", ""); id != "" {
		s.p("Роутер: «%s», id %s", s.Cfg.Str("router.name", ""), id)
	} else {
		s.p("Роутер: id не задан")
	}
	s.p("Демон rtk запущен: %v", s.Svc.Running())
	if s.Ready != nil {
		if r, ok := s.Ready(time.Time{}); ok {
			s.p("Последнее подтверждённое соединение с Telegram: маршрут %s", r)
		} else {
			s.p("Соединение с Telegram демон ещё не подтверждал")
		}
	}
	if s.Status != nil {
		s.p("\n%s", s.Status(ctx))
	}
}

// Rename — `rtk setup --rename [имя]`: сменить имя роутера. Без аргумента — интерактивно с подтверждением.
// Конфиг демон читает при старте, поэтому если он запущен, Rename его перезапускает.
func (s *Setup) Rename(ctx context.Context, newName string) error {
	cur := s.Cfg.Str("router.name", "")
	if newName == "" {
		if cur != "" {
			s.p("Текущее имя роутера: «%s»", cur)
		}
		for {
			n, err := s.ask("Новое имя роутера", cur)
			if err != nil {
				return err
			}
			n = CleanName(n)
			if n == "" {
				s.p("Имя не может быть пустым.")
				continue
			}
			s.p("Имя роутера будет: «%s»", n)
			ok, err := s.yesNo("Верно?", true)
			if err != nil {
				return err
			}
			if ok {
				newName = n
				break
			}
		}
	} else {
		newName = CleanName(newName)
		if newName == "" {
			return errors.New("имя не может быть пустым")
		}
	}
	if err := s.Cfg.Update(map[string]string{"router.name": newName}); err != nil {
		return err
	}
	s.p("✅ Имя роутера: «%s»", newName)
	if s.Svc.Running() {
		err := s.Svc.Stop(ctx)
		if err == nil {
			err = s.Svc.Start(ctx)
		}
		if err != nil {
			s.p("⚠️ Демон не перезапущен (%v): новое имя появится в боте после перезапуска демона.", err)
		} else {
			s.p("Демон перезапущен, чтобы бот увидел новое имя.")
		}
	}
	return nil
}
