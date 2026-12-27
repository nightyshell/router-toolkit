package setup

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/tgapi"
)

const goodToken = "123456789:AAH_fake-token-for-tests_1234567890"

type syncBuf struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}
func (b *syncBuf) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.sb.String() }

// fakeTG — мок Bot API. send(updates) получает текст консоли, чтобы достать код привязки.
type fakeTG struct {
	t       *testing.T
	srv     *httptest.Server
	out     *syncBuf
	mu      sync.Mutex
	sent    []string // "chat|text"
	script  []func(code string) []map[string]any
	nextUID int
	webhook bool
	tokens  map[string]bool
	calls   []string
}

var codeRe = regexp.MustCompile(`Код:\s+([A-Z0-9]{8})`)

func newFake(t *testing.T, out *syncBuf) *fakeTG {
	f := &fakeTG{t: t, out: out, nextUID: 100, tokens: map[string]bool{goodToken: true}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		parts := strings.Split(r.URL.Path, "/")
		tok, method := strings.TrimPrefix(parts[1], "bot"), parts[2]
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, method)
		if !f.tokens[tok] {
			w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
			return
		}
		switch method {
		case "getMe":
			w.Write([]byte(`{"ok":true,"result":{"id":123456789,"is_bot":true,"username":"my_test_bot","first_name":"T"}}`))
		case "getUpdates":
			if f.webhook {
				w.Write([]byte(`{"ok":false,"error_code":409,"description":"Conflict: can't use getUpdates method while webhook is active"}`))
				return
			}
			var ups []map[string]any
			if len(f.script) > 0 {
				m := codeRe.FindStringSubmatch(f.out.String())
				code := ""
				if m != nil {
					code = m[len(m)-1]
					// берём последний выданный код
					all := codeRe.FindAllStringSubmatch(f.out.String(), -1)
					code = all[len(all)-1][1]
				}
				if code != "" {
					step := f.script[0]
					ups = step(code)
					if ups != nil { // nil = «ещё не время», шаг не расходуется
						f.script = f.script[1:]
					}
					for _, u := range ups {
						f.nextUID++
						u["update_id"] = f.nextUID
					}
				}
			}
			b, _ := json.Marshal(map[string]any{"ok": true, "result": ups})
			w.Write(b)
		case "sendMessage":
			f.sent = append(f.sent, r.Form.Get("chat_id")+"|"+r.Form.Get("text"))
			w.Write([]byte(`{"ok":true,"result":{}}`))
		case "deleteWebhook":
			f.webhook = false
			w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func startMsg(user int64, text string) map[string]any {
	return map[string]any{"message": map[string]any{
		"message_id": 1, "from": map[string]any{"id": user}, "chat": map[string]any{"id": user, "type": "private"}, "text": text}}
}

type fakeNet struct {
	srv      string
	ok       bool
	routeOK  bool
	extras   []string
	checks   int
	addCalls []string
}

func (n *fakeNet) Check(context.Context) (bool, string) {
	n.checks++
	if n.ok {
		return true, "(direct)"
	}
	return false, "  direct: таймаут"
}
func (n *fakeNet) AddRoute(_ context.Context, r string) (bool, string) {
	n.addCalls = append(n.addCalls, r)
	if n.routeOK {
		n.ok = true
		n.extras = append(n.extras, r)
		return true, "ok"
	}
	return false, "не работает"
}
func (n *fakeNet) Extras() []string { return n.extras }
func (n *fakeNet) Transport(tok string) tgapi.Transport {
	return &tgapi.Client{Token: tok, Base: n.srv}
}

type fakeSvc struct {
	running                bool
	stops, starts, enables int
	startErr               error
}

func (s *fakeSvc) Running() bool              { return s.running }
func (s *fakeSvc) Stop(context.Context) error { s.stops++; s.running = false; return nil }
func (s *fakeSvc) Enable() error              { s.enables++; return nil }
func (s *fakeSvc) Start(context.Context) error {
	s.starts++
	if s.startErr != nil {
		return s.startErr
	}
	s.running = true
	return nil
}

type env struct {
	s    *Setup
	out  *syncBuf
	tg   *fakeTG
	net  *fakeNet
	svc  *fakeSvc
	path string
}

func newEnv(t *testing.T, input string, conf string) *env {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "rtk.conf")
	if conf != "" {
		os.WriteFile(path, []byte(conf), 0o644)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	tg := newFake(t, out)
	n := &fakeNet{srv: tg.srv.URL, ok: true}
	svc := &fakeSvc{}
	in := bufio.NewReader(strings.NewReader(input))
	s := &Setup{
		Cfg: cfg, In: in, Out: out, Net: n, Svc: svc, Version: "test",
		TTL: 2 * time.Second, MaxFail: 3, PollSec: 0, ReadyWait: time.Second,
		Hostname: func(context.Context) string { return "Keenetic_Test" },
		Ready:    func(time.Time) (string, bool) { return "direct", true },
		Secret: func() (string, bool, error) {
			line, err := in.ReadString('\n')
			return strings.TrimRight(line, "\r\n"), true, errIfEmptyEOF(line, err)
		},
	}
	return &env{s, out, tg, n, svc, path}
}

func (e *env) run(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return e.s.Run(ctx)
}

func (e *env) conf(t *testing.T) *config.Config {
	t.Helper()
	c, err := config.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) sentTo(chat int64, sub string) bool {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	for _, s := range e.tg.sent {
		if strings.HasPrefix(s, strconv.FormatInt(chat, 10)+"|") && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestSetupHappyNoID(t *testing.T) {
	// есть бот? да; токен; ID пропущен; имя — по умолчанию из hostname
	e := newEnv(t, "д\n"+goodToken+"\n\n\n\n", "bot.enabled = false\nbot.token =\nip.services = a\n")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(4242, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	c := e.conf(t)
	if c.Str("bot.token", "") != goodToken || c.Str("bot.allowed_users", "") != "4242" || c.Str("bot.owner_id", "") != "4242" ||
		!c.Bool("bot.enabled", false) || c.Str("bot.username", "") != "my_test_bot" || c.Str("router.name", "") != "Keenetic_Test" ||
		c.Str("ip.services", "") != "a" {
		t.Fatalf("конфиг неверен:\n%s", read(t, e.path))
	}
	if ok, _ := regexp.MatchString(`^[0-9a-f]{32}$`, c.Str("router.id", "")); !ok {
		t.Fatalf("router.id: %q", c.Str("router.id", ""))
	}
	if !c.Has("router.secret") {
		t.Fatal("нет router.secret")
	}
	st, _ := os.Stat(e.path)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("права %v", st.Mode().Perm())
	}
	if strings.Contains(e.out.String(), goodToken) {
		t.Fatalf("токен попал в вывод консоли:\n%s", e.out.String())
	}
	if e.svc.enables != 1 || e.svc.starts != 1 {
		t.Fatalf("сервис: %+v", e.svc)
	}
	if !e.sentTo(4242, "привязан") {
		t.Fatalf("нет приветствия владельцу: %v", e.tg.sent)
	}
	if !strings.Contains(e.out.String(), "https://t.me/my_test_bot?start=") || !strings.Contains(e.out.String(), "@my_test_bot") {
		t.Fatalf("нет ссылки/ника:\n%s", e.out.String())
	}
}

func read(t *testing.T, p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestSetupNoBotShowsInstructions(t *testing.T) {
	e := newEnv(t, "н\n\n"+goodToken+"\n\nname1\n\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(7, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	o := e.out.String()
	for _, w := range []string{"t.me/BotFather", "/newbot", "bot", "токен"} {
		if !strings.Contains(o, w) {
			t.Fatalf("в инструкции нет %q:\n%s", w, o)
		}
	}
	if e.conf(t).Str("router.name", "") != "name1" {
		t.Fatal("имя роутера")
	}
}

func TestSetupExpectedIDWrongUserThenRight(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n555\n\n\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(999, "/start "+code)} }, // чужой с верным кодом
		func(code string) []map[string]any { return []map[string]any{startMsg(555, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if got := e.conf(t).Str("bot.allowed_users", ""); got != "555" {
		t.Fatalf("владелец %q, ожидался 555", got)
	}
	if !e.sentTo(999, "другого Telegram-аккаунта") {
		t.Fatalf("чужому не ответили отказом: %v", e.tg.sent)
	}
	if e.sentTo(999, "привязан") {
		t.Fatal("чужой получил приветствие")
	}
}

func TestSetupIDRejectsUsername(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n@testuser\n888\n\n\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(888, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.out.String(), "Ник не подходит") {
		t.Fatalf("нет отказа для ника:\n%s", e.out.String())
	}
}

func TestSetupAttemptsExhausted(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n\nн\n", "")
	bad := func(string) []map[string]any { return []map[string]any{startMsg(1, "/start AAAAAAAA")} }
	e.tg.script = []func(string) []map[string]any{bad, bad, bad,
		func(code string) []map[string]any { return []map[string]any{startMsg(1, "/start "+code)} }}
	err := e.run(t)
	if err == nil {
		t.Fatal("ожидалась ошибка привязки")
	}
	if e.conf(t).Str("bot.token", "") != "" {
		t.Fatal("конфиг не должен записываться без привязки")
	}
	if e.svc.starts != 0 {
		t.Fatal("демон не должен стартовать")
	}
	if e.sentTo(1, "Код принят") {
		t.Fatal("после лимита верный код не должен приниматься")
	}
}

func TestSetupTTLExpires(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n\nн\n", "")
	e.s.TTL = 300 * time.Millisecond
	err := e.run(t)
	if err == nil || !strings.Contains(e.out.String(), "код истёк") {
		t.Fatalf("err=%v\n%s", err, e.out.String())
	}
	if e.conf(t).Has("bot.token") {
		t.Fatal("конфиг записан")
	}
}

func TestSetupExpiredThenNewCodeBinds(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n\nд\n\n\n", "")
	e.s.TTL = 300 * time.Millisecond
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any {
			if strings.Count(e.out.String(), "Код:") < 2 { // первый код истекает без ответа
				return nil
			}
			return []map[string]any{startMsg(31, "/start "+code)}
		},
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if e.conf(t).Str("bot.allowed_users", "") != "31" {
		t.Fatal("владелец не привязан вторым кодом")
	}
}

func TestSetupRerunKeepsEverything(t *testing.T) {
	conf := "bot.enabled = true\nbot.token = " + goodToken + "\nbot.username = my_test_bot\nbot.owner_id = 4242\nbot.allowed_users = 4242\n" +
		"router.id = aabbccddeeff00112233445566778899\nrouter.name = Home\nrouter.secret = deadbeef\n"
	// оставить бота: д; оставить владельца: д; имя: Enter
	e := newEnv(t, "д\nд\n\n\n", conf)
	e.svc.running = true
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	c := e.conf(t)
	if c.Str("router.id", "") != "aabbccddeeff00112233445566778899" || c.Str("router.secret", "") != "deadbeef" ||
		c.Str("router.name", "") != "Home" || c.Str("bot.allowed_users", "") != "4242" {
		t.Fatalf("повторный запуск изменил данные:\n%s", read(t, e.path))
	}
	if strings.Contains(e.out.String(), "Код:") {
		t.Fatal("привязка при повторном запуске не нужна")
	}
	if e.svc.stops != 1 || e.svc.starts != 1 {
		t.Fatalf("демон должен быть остановлен и запущен: %+v", e.svc)
	}
}

func TestSetupRerunNewTokenRepairs(t *testing.T) {
	// токен меняется → владелец должен подтвердиться кодом заново, router.id сохраняется
	conf := "bot.token = 999999999:OLD_old_old_old_old_old_old_old_0\nbot.owner_id = 4242\nbot.allowed_users = 4242\nrouter.id = aabbccddeeff00112233445566778899\n"
	e := newEnv(t, "н\nд\n"+goodToken+"\n\n\n\n", conf)
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(4242, "/start "+code)} },
	}
	// старый токен не оставляем (ответ «н»), в мок-сервере он неизвестен, но спрашивать getMe для него не нужно
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	c := e.conf(t)
	if c.Str("bot.token", "") != goodToken || c.Str("router.id", "") != "aabbccddeeff00112233445566778899" {
		t.Fatalf("\n%s", read(t, e.path))
	}
	if !strings.Contains(e.out.String(), "Код:") {
		t.Fatal("для нового бота нужна привязка")
	}
}

func TestSetupBadTokensThenGood(t *testing.T) {
	e := newEnv(t, "д\nмусор\n111111111:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB\n"+goodToken+"\n\n\n\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(2, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	o := e.out.String()
	if !strings.Contains(o, "Не похоже на токен") || !strings.Contains(o, "Telegram не принял токен") {
		t.Fatalf("нет сообщений о плохих токенах:\n%s", o)
	}
	if strings.Contains(o, "111111111:BBBB") {
		t.Fatal("плохой токен попал в вывод")
	}
}

func TestSetupNoTelegramAccess(t *testing.T) {
	e := newEnv(t, "д\n0\n", "")
	e.net.ok = false
	err := e.run(t)
	if err == nil || !strings.Contains(e.out.String(), "НЕ реализована") {
		t.Fatalf("err=%v\n%s", err, e.out.String())
	}
	if e.conf(t).Has("bot.token") || e.svc.starts != 0 {
		t.Fatal("ничего не должно быть записано/запущено")
	}
}

func TestSetupManualRouteSaved(t *testing.T) {
	e := newEnv(t, "д\n2\nsocks5://127.0.0.1:1080\n"+goodToken+"\n\n\n\n", "")
	e.net.ok, e.net.routeOK = false, true
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(3, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if got := e.conf(t).Str("tg.proxies", ""); got != "socks5://127.0.0.1:1080" {
		t.Fatalf("tg.proxies=%q", got)
	}
}

func TestSetupWebhookConflict(t *testing.T) {
	e := newEnv(t, "д\n"+goodToken+"\n\nд\n\n\n", "")
	e.tg.webhook = true
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(8, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if e.tg.webhook {
		t.Fatal("webhook должен быть снят после подтверждения")
	}
}

func TestSetupFailureRestartsDaemon(t *testing.T) {
	e := newEnv(t, "д\n0\n", "")
	e.net.ok = false
	e.svc.running = true
	if err := e.run(t); err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if e.svc.stops != 1 || e.svc.starts != 1 || !e.svc.running {
		t.Fatalf("демон должен вернуться: %+v", e.svc)
	}
}

func TestResetAndStatus(t *testing.T) {
	conf := "bot.enabled = true\nbot.token = " + goodToken + "\nbot.username = my_test_bot\nbot.owner_id = 4242\nbot.allowed_users = 4242\n" +
		"router.id = aabbccddeeff00112233445566778899\nrouter.name = Home\nrouter.secret = deadbeef\nip.services = keep\n"
	e := newEnv(t, "нет\n", conf)
	if err := e.s.Reset(context.Background(), false); err == nil {
		t.Fatal("без слова reset сброс не должен проходить")
	}
	if !e.conf(t).Has("bot.token") {
		t.Fatal("токен стёрт без подтверждения")
	}
	e2 := newEnv(t, "reset\n", conf)
	e2.svc.running = true
	if err := e2.s.Reset(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	c := e2.conf(t)
	if c.Has("bot.token") || c.Has("bot.owner_id") || c.Has("router.id") || c.Has("router.secret") || c.Bool("bot.enabled", true) {
		t.Fatalf("после reset:\n%s", read(t, e2.path))
	}
	if c.Str("ip.services", "") != "keep" {
		t.Fatal("посторонние настройки должны сохраниться")
	}
	if e2.svc.running {
		t.Fatal("демон должен быть остановлен")
	}

	e3 := newEnv(t, "", conf)
	e3.s.PrintStatus(context.Background())
	o := e3.out.String()
	if strings.Contains(o, "AAH_fake") {
		t.Fatalf("статус показывает токен:\n%s", o)
	}
	for _, w := range []string{"@my_test_bot", "123456789:****", "4242", "Home", "aabbccddeeff00112233445566778899"} {
		if !strings.Contains(o, w) {
			t.Fatalf("в статусе нет %q:\n%s", w, o)
		}
	}
}

func TestTokenScrubbedFromErrors(t *testing.T) {
	c := &tgapi.Client{Token: goodToken, Base: "http://127.0.0.1:1"}
	_, err := tgapi.GetMe(context.Background(), c)
	if err == nil || strings.Contains(err.Error(), goodToken) {
		t.Fatalf("токен в тексте ошибки: %v", err)
	}
}

func TestCleanName(t *testing.T) {
	if got := CleanName("  Дом\n#1\x00 "); got != "Дом1" {
		t.Fatalf("%q", got)
	}
	if n := len([]rune(CleanName(strings.Repeat("я", 100)))); n != 40 {
		t.Fatal(n)
	}
}

func TestParseYesNoNormalized(t *testing.T) {
	yes := []string{"д", "Д", "да", "ДА", "Да", "y", "Y", "yes", "YES", "\ufeffд", "д\r", " д ", "\x1b[Aд", "д\x1b[3~", "да."}
	no := []string{"н", "Н", "нет", "НЕТ", "n", "no", "\ufeffн\r"}
	for _, s := range yes {
		if v, ok := parseYesNo(s); !ok || !v {
			t.Errorf("yes %q -> %v %v", s, v, ok)
		}
	}
	for _, s := range no {
		if v, ok := parseYesNo(s); !ok || v {
			t.Errorf("no %q -> %v %v", s, v, ok)
		}
	}
	for _, s := range []string{"может", "x", ""} {
		if _, ok := parseYesNo(s); ok {
			t.Errorf("не должно распознаваться: %q", s)
		}
	}
}

func TestFirstAnswerWithJunkAccepted(t *testing.T) {
	// как на железе: первый ответ «д» с мусором (BOM) раньше отклонялся
	e := newEnv(t, "\ufeffд\r\n"+goodToken+"\n\n\n\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(5, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if strings.Contains(e.out.String(), "Не понял ответ") || strings.Contains(e.out.String(), "Ответьте") {
		t.Fatalf("ответ отклонён:\n%s", e.out.String())
	}
}

func TestRouterNameBackspaceAndConfirm(t *testing.T) {
	// «Туц» + три DEL + «New router 1», затем подтверждение имени «д»
	e := newEnv(t, "д\n"+goodToken+"\n\nТуц\x7f\x7f\x7fNew router 1\nд\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(6, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if got := e.conf(t).Str("router.name", ""); got != "New router 1" {
		t.Fatalf("имя %q", got)
	}
	if !strings.Contains(e.out.String(), "Имя роутера будет: «New router 1»") {
		t.Fatalf("нет показа имени:\n%s", e.out.String())
	}
}

func TestRouterNameRejectedThenRetyped(t *testing.T) {
	// подтверждение «н» → повторный ввод
	e := newEnv(t, "д\n"+goodToken+"\n\nПлохое\nн\nХорошее\nд\n", "")
	e.tg.script = []func(string) []map[string]any{
		func(code string) []map[string]any { return []map[string]any{startMsg(6, "/start "+code)} },
	}
	if err := e.run(t); err != nil {
		t.Fatalf("%v\n%s", err, e.out.String())
	}
	if got := e.conf(t).Str("router.name", ""); got != "Хорошее" {
		t.Fatalf("имя %q", got)
	}
}

func TestRenameCLI(t *testing.T) {
	e := newEnv(t, "", "router.name = Old\n")
	e.svc.running = true
	if err := e.s.Rename(context.Background(), "Новое имя"); err != nil {
		t.Fatal(err)
	}
	if got := e.conf(t).Str("router.name", ""); got != "Новое имя" {
		t.Fatalf("%q", got)
	}
	if e.svc.stops != 1 || e.svc.starts != 1 {
		t.Fatalf("демон должен перезапуститься: %+v", e.svc)
	}
}
