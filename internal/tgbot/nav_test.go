package tgbot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// mockTG записывает все вызовы Bot API.
type mockTG struct {
	mu    sync.Mutex
	calls []call
	next  int64
	srv   *httptest.Server
	res   map[string]string // готовые ответы по методам (result); "ERR:<текст>" — ошибка API
	fail  func(call) string // если вернёт непустое — ответ ok:false с этим описанием
}

type call struct {
	Method string
	Form   map[string]string
	Files  map[string][]byte // загруженные файлы (multipart) по имени поля
}

func newMock(t *testing.T) *mockTG {
	m := &mockTG{next: 100}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		method := parts[len(parts)-1]
		f := map[string]string{}
		var files map[string][]byte
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			r.ParseMultipartForm(8 << 20)
			if r.MultipartForm != nil {
				for k, v := range r.MultipartForm.Value {
					f[k] = v[0]
				}
				files = map[string][]byte{}
				for k, fh := range r.MultipartForm.File {
					fl, _ := fh[0].Open()
					b, _ := io.ReadAll(fl)
					fl.Close()
					files[k] = b
					f["file:"+k] = fh[0].Filename + "|" + fh[0].Header.Get("Content-Type")
				}
			}
		} else {
			r.ParseForm()
			for k := range r.Form {
				f[k] = r.Form.Get(k)
			}
		}
		m.mu.Lock()
		m.calls = append(m.calls, call{method, f, files})
		m.next++
		id := m.next
		res, hasRes := m.res[method]
		fail := m.fail
		m.mu.Unlock()
		if fail != nil {
			if d := fail(call{method, f, files}); d != "" {
				fmt.Fprintf(w, `{"ok":false,"description":%q}`, d)
				return
			}
		}
		if hasRes {
			fmt.Fprintf(w, `{"ok":true,"result":%s}`, res)
			return
		}
		if method == "sendMessage" || method == "sendPhoto" || method == "sendDocument" {
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, id)
			return
		}
		w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockTG) all() []call {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]call(nil), m.calls...)
}

// dump — все запросы одной строкой (для поиска кнопок и текстов).
func (m *mockTG) dump() string {
	var b strings.Builder
	for _, c := range m.all() {
		fmt.Fprintf(&b, "%v\n", c.Form)
	}
	return b.String()
}

func (m *mockTG) count(method string) int {
	n := 0
	for _, c := range m.all() {
		if c.Method == method {
			n++
		}
	}
	return n
}

func (m *mockTG) last(method string) (call, bool) {
	cs := m.all()
	for i := len(cs) - 1; i >= 0; i-- {
		if cs[i].Method == method {
			return cs[i], true
		}
	}
	return call{}, false
}

type kb struct {
	InlineKeyboard [][]struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	} `json:"inline_keyboard"`
}

func buttonsOf(c call) []struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
} {
	var k kb
	json.Unmarshal([]byte(c.Form["reply_markup"]), &k)
	var out []struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	}
	for _, r := range k.InlineKeyboard {
		out = append(out, r...)
	}
	return out
}

// --- тестовые модули, повторяющие состав меню реального rtk ---

type fakeMod struct {
	name string
	cmds []core.Command
}

func (f fakeMod) Name() string                         { return f.name }
func (fakeMod) Start(context.Context, *core.Env) error { return nil }
func (f fakeMod) Commands() []core.Command             { return f.cmds }

var registered bool

func bigText(lines int) string {
	var sb strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&sb, "строка %03d — запись журнала с кириллицей и emoji 📟\n", i)
	}
	return sb.String()
}

func out(s string) func(context.Context, *core.Env, []string) error {
	return func(_ context.Context, env *core.Env, _ []string) error {
		fmt.Fprint(env.Out, s)
		return nil
	}
}

func registerFake() {
	if registered {
		return
	}
	registered = true
	c := func(name, label, menu string, run func(context.Context, *core.Env, []string) error, admin bool) core.Command {
		return core.Command{Name: name, Label: label, Help: label + " [cli-doc]", TG: true, Menu: menu, Admin: admin, Run: run}
	}
	core.Register(fakeMod{"router", []core.Command{
		c("version", "Модель и версия", "⚙️ Управление", out("model"), false),
		{Name: "rawget", Label: "Сырой ответ RCI", Help: "rawget show/<путь>", TG: true, Menu: "🩺 Диагностика", Run: func(_ context.Context, env *core.Env, a []string) error {
			fmt.Fprintf(env.Out, "RAW %v", a)
			return nil
		}, Input: &core.Input{Prompt: "Пришлите путь, например show/ip/hotspot", Quick: []string{"show/ip/hotspot", "show/interface"}}},
		{Name: "fancy", Label: "Красивый вывод", Help: "fancy", TG: true, Menu: "🩺 Диагностика", Raw: true, Run: func(_ context.Context, env *core.Env, a []string) error {
			if hasFlag(a, "--raw") {
				fmt.Fprint(env.Out, "{raw}")
				return nil
			}
			env.SetHTML()
			env.AddButton("Подробнее", "cx:router_fancy --more")
			fmt.Fprint(env.Out, "<b>Карточка</b> &lt;ok&gt;")
			return nil
		}},
		c("log", "Системный журнал", "🩺 Диагностика", func(_ context.Context, env *core.Env, _ []string) error {
			env.SetLog()
			fmt.Fprint(env.Out, bigText(300))
			return nil
		}, false),
		c("components", "Компоненты и обновления", "📦 Приложения", out(bigText(120)), false),
		c("processes", "Процессы роутера", "🩺 Диагностика", out(bigText(200)), false),
		c("clients", "Устройства в сети", "🩺 Диагностика", out(bigText(80)), false),
		c("ifaces", "Интерфейсы", "🩺 Диагностика", out("ifaces"), false),
		c("wifi", "Wi-Fi клиенты", "🩺 Диагностика", out("wifi"), false),
		c("nat", "NAT и проброс портов", "🩺 Диагностика", out("nat"), false),
		c("usb", "USB-устройства", "💾 Накопители и USB", out("usb"), false),
	}})
	core.Register(fakeMod{"remote", []core.Command{
		c("open", "Открыть доступ", "🔓 Удалённый доступ", func(_ context.Context, env *core.Env, a []string) error {
			fmt.Fprintf(env.Out, "OPEN %v\nhttps://example.trycloudflare.com", a)
			return nil
		}, true),
		c("close", "Закрыть доступ", "🔓 Удалённый доступ", func(_ context.Context, env *core.Env, a []string) error {
			fmt.Fprintf(env.Out, "CLOSE %v", a)
			return nil
		}, false),
		c("status", "Открытые доступы", "🔓 Удалённый доступ", out("none"), false),
	}})
	core.Register(fakeMod{"warp", []core.Command{c("register", "Получить профиль WARP", "🩺 Диагностика", out("warp"), true)}})
	core.Register(fakeMod{"net", []core.Command{
		c("ip", "Белый или серый IP", "🌐 Интернет", out("СЕРЫЙ"), false),
		c("tg", "Доступ к Telegram", "🌐 Интернет", out("tg"), false),
	}})
	core.Register(fakeMod{"pkg", []core.Command{c("profiles", "Наборы пакетов", "📦 Приложения", out("profiles"), false)}})
}

func newTestBot(t *testing.T, m *mockTG) *Bot {
	registerFake()
	cfg, _ := config.Load("/nonexistent")
	b := &Bot{Token: "T", Allowed: map[int64]bool{1: true}, APIBase: m.srv.URL, Env: &core.Env{Cfg: cfg},
		hc: &http.Client{Timeout: 5 * time.Second}, KBNoticeDelay: -1, SecretTTL: -1}
	b.busy = map[int64]bool{}
	b.pending = map[string]chan string{}
	return b
}

func cb(chat, msg int64, data string) update {
	return update{Callback: &struct {
		ID   string `json:"id"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Message *message `json:"message"`
		Data    string   `json:"data"`
	}{ID: "cb1", From: struct {
		ID int64 `json:"id"`
	}{1}, Message: &message{MessageID: msg, Chat: struct {
		ID int64 `json:"id"`
	}{chat}}, Data: data}}
}

func txt(chat int64, text string) update {
	return update{Message: &message{From: struct {
		ID int64 `json:"id"`
	}{1}, Chat: struct {
		ID int64 `json:"id"`
	}{chat}, Text: text}}
}

func waitIdle(b *Bot, chat int64) {
	for i := 0; i < 200; i++ {
		b.mu.Lock()
		busy := b.busy[chat]
		b.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNavigationEditsSameMessage(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.dispatch(ctx, txt(10, "/menu"))
	// первое сообщение: служебное (снятие старой клавиатуры) + меню
	if m.count("sendMessage") != 2 {
		t.Fatalf("меню должно быть новым сообщением: %d", m.count("sendMessage"))
	}
	// нажатия: раздел, назад, статус — только editMessageText
	for _, d := range []string{"m:⚙️ Обслуживание", "home:", "status:", "home:", "m:🛠 Для опытных"} {
		b.dispatch(ctx, cb(10, 102, d))
	}
	if m.count("sendMessage") != 2 {
		t.Fatalf("навигация отправила новые сообщения: send=%d", m.count("sendMessage"))
	}
	if m.count("editMessageText") != 5 {
		t.Fatalf("edit=%d", m.count("editMessageText"))
	}
	if m.count("answerCallbackQuery") != 5 {
		t.Fatalf("каждый callback должен получить answerCallbackQuery: %d", m.count("answerCallbackQuery"))
	}
	for _, c := range m.all() {
		if c.Method == "editMessageText" && c.Form["message_id"] != "102" {
			t.Fatalf("редактируется не то сообщение: %s", c.Form["message_id"])
		}
	}
}

func TestAllMenuSectionsLabels(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.dispatch(ctx, txt(10, "/menu"))
	menu, _ := m.last("sendMessage")
	var sections []string
	for _, bt := range buttonsOf(menu) {
		if strings.HasPrefix(bt.Data, "m:") {
			sections = append(sections, strings.TrimPrefix(bt.Data, "m:"))
		}
	}
	if len(sections) < 5 {
		t.Fatalf("разделов мало: %v", sections)
	}
	seen := map[string]bool{}
	for i := 0; i < len(sections); i++ {
		sec := sections[i]
		if seen[sec] {
			continue
		}
		seen[sec] = true
		b.dispatch(ctx, cb(10, 101, "m:"+sec))
		c, _ := m.last("editMessageText")
		bs := buttonsOf(c)
		for _, bt := range bs { // подразделы
			if strings.HasPrefix(bt.Data, "m:") && strings.HasSuffix(bt.Text, "›") {
				sections = append(sections, strings.TrimPrefix(bt.Data, "m:"))
			}
		}
		if !strings.Contains(c.Form["reply_markup"], "◀️ Назад") {
			t.Errorf("%s: нет «◀️ Назад»", sec)
		}
		if len(bs) == 0 {
			t.Fatalf("%s: нет кнопок", sec)
		}
		for _, bt := range bs {
			lbl := bt.Text
			if !utf8.ValidString(lbl) {
				t.Errorf("%s: невалидный UTF-8 в подписи %q", sec, lbl)
			}
			if textx.Runes(lbl) > labelMax+3 { // + «⚠️ »
				t.Errorf("%s: подпись длиннее лимита: %q (%d)", sec, lbl, textx.Runes(lbl))
			}
			for _, bad := range []string{"[cli-doc]", "[rci-used]", "<", ">", "--"} {
				if strings.Contains(lbl, bad) {
					t.Errorf("%s: подпись содержит %q: %q", sec, bad, lbl)
				}
			}
			if len(bt.Data) > 64 {
				t.Errorf("callback_data > 64 байт: %q", bt.Data)
			}
		}
	}
}

func TestLongResultPaginated(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "m:🛠 Для опытных"))
	b.dispatch(ctx, cb(10, 101, "c:router_log"))
	waitIdle(b, 10)
	c, _ := m.last("editMessageText")
	var hasPrev, hasNext bool
	for _, bt := range buttonsOf(c) {
		if bt.Text == "◀" {
			hasPrev = true
		}
		if bt.Text == "▶" {
			hasNext = true
		}
	}
	if !hasPrev || hasNext {
		t.Fatalf("журнал открывается на последней странице, ожидалась только ◀: prev=%v next=%v", hasPrev, hasNext)
	}
	if textx.Runes(c.Form["text"]) > 4096 || !utf8.ValidString(c.Form["text"]) {
		t.Fatal("страница вне лимита")
	}
	if m.count("sendMessage") != 0 {
		t.Fatal("результат не должен быть новым сообщением при нажатии кнопки")
	}
	b.dispatch(ctx, cb(10, 101, "pg:0")) // ⏮
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], `"1/`) {
		t.Fatalf("нет счётчика страниц: %s", c.Form["reply_markup"])
	}
}

func TestRemoteOpenWizard(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks = Hooks{
		Apps: func() []AppInfo {
			return []AppInfo{{ID: "awg-manager", Name: "AWG Manager", Port: 2222, Running: true, HTTP: true},
				{ID: "ssh", Name: "SSH", Port: 222, HTTP: false}}
		},
		IPKind: func(context.Context) (bool, string) { return false, "IP: СЕРЫЙ" },
		Opens: func() []OpenAccess {
			return []OpenAccess{{App: "awg-manager", Title: "AWG Manager", Kind: "туннель cloudflared", Detail: "https://x"}}
		},
	}
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "c:remote_open"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "Выберите приложение") || !strings.Contains(c.Form["reply_markup"], "w:oa:awg-manager") {
		t.Fatalf("шаг 1: %s %s", c.Form["text"], c.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "w:oa:awg-manager"))
	c, _ = m.last("editMessageText")
	for _, h := range []string{"w:oh:1", "w:oh:3", "w:oh:24"} {
		if !strings.Contains(c.Form["reply_markup"], h) {
			t.Fatalf("нет срока %s", h)
		}
	}
	// серый IP: срок выбран — туннель открывается сразу (2 нажатия: приложение → срок)
	b.dispatch(ctx, cb(10, 101, "w:oh:3"))
	waitIdle(b, 10)
	c, _ = m.last("editMessageText")
	if strings.Contains(m.dump(), "w:om:") || strings.Contains(m.dump(), "w:oc:yes") {
		t.Fatal("серый IP: экранов выбора способа и подтверждения быть не должно")
	}
	if !strings.Contains(c.Form["text"], "OPEN [awg-manager 3 --tunnel]") || !strings.Contains(c.Form["text"], "https://") {
		t.Fatalf("результат: %s", c.Form["text"])
	}
	if m.count("sendMessage") != 0 {
		t.Fatal("мастер не должен слать новые сообщения")
	}

	// закрыть
	b.dispatch(ctx, cb(10, 101, "c:remote_close"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:cl:0") {
		t.Fatalf("список открытых: %s", c.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "w:cl:0"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:cc:awg-manager") {
		t.Fatal("нет подтверждения закрытия")
	}
	b.dispatch(ctx, cb(10, 101, "w:cc:awg-manager"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "CLOSE [awg-manager]") {
		t.Fatalf("закрытие: %s", c.Form["text"])
	}
}

func TestWhiteIPOffersPort(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks = Hooks{
		Apps:   func() []AppInfo { return []AppInfo{{ID: "z2k", Name: "z2k", HTTP: true}} },
		IPKind: func(context.Context) (bool, string) { return true, "IP: БЕЛЫЙ" },
	}
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "c:remote_open"))
	b.dispatch(ctx, cb(10, 101, "w:oa:z2k"))
	b.dispatch(ctx, cb(10, 101, "w:oh:24"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "w:om:port") || !strings.Contains(c.Form["reply_markup"], "w:om:tunnel") {
		t.Fatalf("белый IP: нужны оба способа: %s", c.Form["reply_markup"])
	}
	// выбор способа открывает доступ сразу, без «⚠️ Да, открыть»
	b.dispatch(ctx, cb(10, 101, "w:om:port"))
	waitIdle(b, 10)
	c, _ = m.last("editMessageText")
	if strings.Contains(m.dump(), "w:oc:yes") || !strings.Contains(c.Form["text"], "OPEN [z2k 24 --port]") {
		t.Fatalf("белый IP: порт должен открыться сразу: %s", c.Form["text"])
	}
}

func TestWizardOldConfirmButtonCompatible(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.Hooks = Hooks{
		Apps:   func() []AppInfo { return []AppInfo{{ID: "z2k", Name: "z2k", HTTP: true}} },
		IPKind: func(context.Context) (bool, string) { return true, "IP: БЕЛЫЙ" },
	}
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "w:oc:yes")) // старая кнопка без выбранного мастера — ничего не делает
	waitIdle(b, 10)
	if strings.Contains(m.dump(), "OPEN [") {
		t.Fatal("w:oc:yes без выбора не должен открывать доступ")
	}
}

func TestRenameFlow(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	var saved string
	b.Hooks = Hooks{Rename: func(n string) error { saved = n; return nil }}
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "m:⚙️ Обслуживание"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "rn:") {
		t.Fatal("нет кнопки «Имя роутера» в разделе Обслуживание")
	}
	b.dispatch(ctx, cb(10, 101, "rn:"))
	// пользователь набрал по-русски, стёр и ввёл новое имя; в потоке остались DEL
	b.dispatch(ctx, txt(10, "Туц\x7f\x7f\x7fNew router 1"))
	if saved != "New router 1" {
		t.Fatalf("сохранено %q", saved)
	}
}
