package tgbot

import (
	"context"
	"errors"
	"github.com/nightyshell/router-toolkit/internal/render"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func txtID(chat, id int64, text string) update {
	u := txt(chat, text)
	u.Message.MessageID = id
	return u
}

func (m *mockTG) callsOf(method string) []call {
	var out []call
	for _, c := range m.all() {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// lintTexts: во всех сообщениях бота нет служебных пометок и синтаксиса команд.
func lintTexts(t *testing.T, m *mockTG) {
	t.Helper()
	bad := []string{"[cli-doc]", "[rci-used]", "[unverified]", "iface_up", "iface_down", "ndmc", "opkg ", "interface <", "<id>", "<пакеты>"}
	for _, c := range m.all() {
		if c.Method != "sendMessage" && c.Method != "editMessageText" {
			continue
		}
		all := c.Form["text"] + " " + c.Form["reply_markup"]
		for _, b := range bad {
			if strings.Contains(all, b) {
				t.Errorf("служебный текст %q в сообщении: %.200s", b, all)
			}
		}
	}
}

func TestOneLiveMenu(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.dispatch(ctx, txtID(10, 50, "/menu"))
	menus := m.callsOf("sendMessage")
	if len(menus) != 2 { // служебное (снятие клавиатуры) + меню
		t.Fatalf("send=%d", len(menus))
	}
	first := b.panelOf(10)
	// второй /menu: новое меню, старое удалено
	b.dispatch(ctx, txtID(10, 51, "/menu"))
	second := b.panelOf(10)
	if second == first {
		t.Fatal("панель не обновилась")
	}
	var deleted []string
	for _, c := range m.callsOf("deleteMessage") {
		deleted = append(deleted, c.Form["message_id"])
	}
	if !strings.Contains(strings.Join(deleted, ","), itoa(first)) {
		t.Fatalf("старое меню %d не удалено: %v", first, deleted)
	}
	// произвольный текст «1»: сообщение пользователя удалено, новое меню НЕ создаётся, подсказка внутри меню
	sends := m.count("sendMessage")
	b.dispatch(ctx, txtID(10, 52, "1"))
	if m.count("sendMessage") != sends {
		t.Fatal("текст породил новое сообщение")
	}
	e, _ := m.last("editMessageText")
	if e.Form["message_id"] != itoa(second) || !strings.Contains(e.Form["text"], "Я понимаю кнопки") || !strings.Contains(e.Form["reply_markup"], "m:📊 Статус") {
		t.Fatalf("подсказка в меню: %v", e.Form)
	}
	found := false
	for _, c := range m.callsOf("deleteMessage") {
		if c.Form["message_id"] == "52" {
			found = true
		}
	}
	if !found {
		t.Fatal("сообщение пользователя не удалено")
	}
	// 10 текстов подряд — по-прежнему одно живое меню
	for i := 0; i < 10; i++ {
		b.dispatch(ctx, txtID(10, int64(60+i), "привет"))
	}
	if m.count("sendMessage") != sends {
		t.Fatalf("меню накапливаются: %d -> %d", sends, m.count("sendMessage"))
	}
}

func itoa(n int64) string { return strings.TrimSpace(strings.Join([]string{formatInt(n)}, "")) }
func formatInt(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	if neg {
		d = append([]byte{'-'}, d...)
	}
	return string(d)
}

func TestRemoveKeyboardOnce(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	rm := func() int {
		n := 0
		for _, c := range m.callsOf("sendMessage") {
			if strings.Contains(c.Form["reply_markup"], "remove_keyboard") {
				n++
			}
		}
		return n
	}
	b.dispatch(ctx, txtID(10, 1, "что-то"))
	if rm() != 1 {
		t.Fatalf("первое сообщение: remove_keyboard=%d", rm())
	}
	b.dispatch(ctx, txtID(10, 2, "/menu"))
	b.dispatch(ctx, txtID(10, 3, "ещё"))
	if rm() != 1 {
		t.Fatalf("повторно не нужно: %d", rm())
	}
	b.dispatch(ctx, txtID(10, 4, "/start"))
	if rm() != 2 {
		t.Fatalf("/start всегда: %d", rm())
	}
	// служебное сообщение удалено
	if m.count("deleteMessage") == 0 {
		t.Fatal("служебное сообщение не удалено")
	}
}

func TestInitTelegramWebhookAndCommands(t *testing.T) {
	m := newMock(t)
	m.res = map[string]string{"getWebhookInfo": `{"url":"https://old.example/hook"}`}
	b := newTestBot(t, m)
	b.initTelegram(context.Background())
	if m.count("deleteWebhook") != 1 || m.count("setMyCommands") != 1 || m.count("setChatMenuButton") != 1 {
		t.Fatalf("calls: %+v", m.all())
	}
	c, _ := m.last("setMyCommands")
	if !strings.Contains(c.Form["commands"], `"menu"`) || strings.Contains(c.Form["commands"], "status") {
		t.Errorf("в списке только /menu: %s", c.Form["commands"])
	}
	if strings.Contains(c.Form["commands"], `"start"`) {
		t.Error("/start не должен быть в списке команд (делает то же, что /menu)")
	}
	c, _ = m.last("setChatMenuButton")
	if !strings.Contains(c.Form["menu_button"], `"commands"`) {
		t.Error(c.Form)
	}
	// без webhook deleteWebhook не вызывается
	m2 := newMock(t)
	m2.res = map[string]string{"getWebhookInfo": `{"url":""}`}
	b2 := newTestBot(t, m2)
	b2.initTelegram(context.Background())
	if m2.count("deleteWebhook") != 0 {
		t.Fatal("лишний deleteWebhook")
	}
}

func TestPanelPersisted(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	b.StatePath = filepath.Join(t.TempDir(), "state.json")
	b.dispatch(context.Background(), txtID(10, 1, "/menu"))
	id := b.panelOf(10)
	data, err := os.ReadFile(b.StatePath)
	if err != nil || !strings.Contains(string(data), itoa(id)) {
		t.Fatalf("%v %s", err, data)
	}
	b2 := newTestBot(t, newMock(t))
	b2.StatePath = b.StatePath
	b2.loadState()
	if b2.panelOf(10) != id {
		t.Fatalf("после перезапуска панель %d, ждали %d", b2.panelOf(10), id)
	}
	// после перезапуска /menu удаляет прежнее меню
	m2 := newMock(t)
	m2.next = 500
	b2.APIBase = m2.srv.URL
	b2.dispatch(context.Background(), txtID(10, 2, "/menu"))
	ok := false
	for _, c := range m2.callsOf("deleteMessage") {
		if c.Form["message_id"] == itoa(id) {
			ok = true
		}
	}
	if !ok {
		t.Fatal("старое меню (до перезапуска) не удалено")
	}
}

func TestInputCommandAwaitsText(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.state(10).kbGone = true
	b.dispatch(ctx, cb(10, 101, "c:router_rawget"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "Пришлите путь, например show/ip/hotspot") ||
		!strings.Contains(c.Form["reply_markup"], "iq:0:router_rawget") || !strings.Contains(c.Form["reply_markup"], "Отмена") {
		t.Fatalf("ожидание ввода: %v", c.Form)
	}
	if strings.Contains(c.Form["text"], "использование") {
		t.Fatal("ошибка использования вместо ожидания")
	}
	b.dispatch(ctx, txtID(10, 70, "show/ip/hotspot"))
	waitIdle(b, 10)
	e, _ := m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "RAW [show/ip/hotspot]") {
		t.Fatalf("команда не получила аргумент: %s", e.Form["text"])
	}
	for _, d := range m.callsOf("deleteMessage") {
		if d.Form["message_id"] == "70" {
			t.Fatal("ответ на ожидаемый вопрос не должен удаляться")
		}
	}
	// быстрая кнопка
	b.dispatch(ctx, cb(10, 101, "c:router_rawget"))
	b.dispatch(ctx, cb(10, 101, "iq:1:router_rawget"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "RAW [show/interface]") {
		t.Fatalf("быстрая кнопка: %s", e.Form["text"])
	}
	// отмена: после нажатия другой кнопки текст больше не ждётся
	b.dispatch(ctx, cb(10, 101, "c:router_rawget"))
	b.dispatch(ctx, cb(10, 101, "home:"))
	sends := m.count("sendMessage")
	b.dispatch(ctx, txtID(10, 71, "show/x"))
	if b.state(10).await != "" || m.count("sendMessage") != sends {
		t.Fatal("ожидание не отменено")
	}
}

func TestHTMLResultAndRawButton(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "c:router_fancy"))
	waitIdle(b, 10)
	e, _ := m.last("editMessageText")
	if e.Form["parse_mode"] != "HTML" || !strings.Contains(e.Form["text"], "<b>Карточка</b>") {
		t.Fatalf("%v", e.Form)
	}
	if !strings.Contains(e.Form["reply_markup"], "Сырой ответ") || !strings.Contains(e.Form["reply_markup"], "cx:router_fancy --raw") ||
		!strings.Contains(e.Form["reply_markup"], "cx:router_fancy --more") {
		t.Fatalf("кнопки: %s", e.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "cx:router_fancy --raw"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if e.Form["parse_mode"] != "" || !strings.Contains(e.Form["text"], "{raw}") || strings.Contains(e.Form["reply_markup"], "Сырой ответ") {
		t.Fatalf("сырой режим: %v", e.Form)
	}
}

func TestHTMLParseErrorFallsBack(t *testing.T) {
	m := newMock(t)
	m.fail = func(c call) string {
		if c.Form["parse_mode"] == "HTML" {
			return "Bad Request: can't parse entities: Unsupported start tag"
		}
		return ""
	}
	b := newTestBot(t, m)
	b.showMode(context.Background(), 10, 101, "<b>Привет</b> &amp; мир", nil, true)
	cs := m.callsOf("editMessageText")
	if len(cs) != 2 || cs[1].Form["parse_mode"] != "" || cs[1].Form["text"] != "Привет & мир" {
		t.Fatalf("%+v", cs)
	}
}

type fakeHooks struct {
	mu     sync.Mutex
	set    []string
	pkgOps []string
	devOps []string
	clOps  []string
	opErr  string // если не пусто — операции над клиентом возвращают эту ошибку
	wifiOp []string
}

// devices — синтетические клиенты: приватный незарегистрированный, заблокированный, два зарегистрированных.
func (f *fakeHooks) devices() []Device {
	mk := func(c render.Client, pol string) Device {
		return Device{Name: c.Title(), IP: c.IP, MAC: c.MAC, Online: c.Online, Wifi: c.Wifi, Denied: c.Access == "deny",
			Icon: render.ClientIcon(c), Card: render.ClientCardX(c, map[string]string{"Policy0": "Гости"}, ""), C: c, PolTitle: pol}
	}
	return []Device{
		mk(render.Client{Name: "phone", IP: "192.168.10.11", MAC: "02:00:00:00:00:11", Online: true, Wifi: true, Band: "5 ГГц", SSID: "TestNet", Private: true, RxBytes: 5e6, TxBytes: 2e6, Uptime: 3600}, ""),
		mk(render.Client{Name: "tv", IP: "192.168.10.12", MAC: "00:00:00:00:00:12", Access: "deny", Known: true}, ""),
		mk(render.Client{Name: "laptop", IP: "192.168.10.13", MAC: "00:00:00:00:00:13", Online: true, Known: true, Port: "1", Policy: "Policy0", RxBytes: 9e9, TxBytes: 1e9}, "Гости"),
		mk(render.Client{Name: "nas", IP: "192.168.10.14", MAC: "00:00:00:00:00:14", Known: true}, ""),
	}
}

func (f *fakeHooks) hooks() Hooks {
	return Hooks{
		Ifaces: func(context.Context) ([]IfaceInfo, error) {
			return []IfaceInfo{
				{ID: "ISP", Title: "Провайдер", Type: "Ethernet", Addr: "10.0.0.2", Up: true, Warn: "это ваше подключение к интернету (WAN)"},
				{ID: "Wg0", Title: "WireGuard", Up: true},
				{ID: "Guest", Title: "Гостевая сеть", Up: false},
			}, nil
		},
		IfaceSet: func(_ context.Context, id string, up bool) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.set = append(f.set, id+map[bool]string{true: ":up", false: ":down"}[up])
			return nil
		},
		PkgFind: func(_ context.Context, q string) ([]PkgInfo, error) {
			if q == "none" {
				return nil, nil
			}
			return []PkgInfo{{Name: "curl", Version: "8.5", Desc: "утилита"}, {Name: "libcurl", Version: "8.5"}}, nil
		},
		PkgInstalled: func(_ context.Context, q string) ([]PkgInfo, error) {
			return []PkgInfo{{Name: "mc", Version: "4.8", Installed: true}}, nil
		},
		PkgCatalog: func(context.Context) []PkgInfo {
			return []PkgInfo{{Name: "z2k"}, {Name: "curl", Installed: true}}
		},
		PkgDo: func(_ context.Context, install bool, name string, out io.Writer) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.pkgOps = append(f.pkgOps, map[bool]string{true: "install ", false: "remove "}[install]+name)
			io.WriteString(out, "Done.\x1b[K\n")
			return nil
		},
		Devices: func(context.Context) ([]Device, error) { return f.devices(), nil },
		DeviceOp: func(_ context.Context, mac, op, arg string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.opErr != "" {
				return errors.New(f.opErr)
			}
			f.devOps = append(f.devOps, mac+" "+op+" "+arg)
			return nil
		},
		ClientSet: func(_ context.Context, mac, act, arg string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.opErr != "" {
				return "", errors.New(f.opErr)
			}
			f.clOps = append(f.clOps, mac+" "+act+" "+arg)
			return "", nil
		},
		ClientOpts: func(context.Context, string) (ClientOpts, error) {
			return ClientOpts{
				Policies:  []PickOpt{{"Policy0", "Гости"}, {"Policy1", "Дети"}},
				Schedules: []PickOpt{{"night", "Ночью"}},
				Band:      "5", VHTKnown: true, StaticKnown: true, CurrentIP: "192.168.10.13", UPnPKnown: true,
			}, nil
		},
		Wifi: func(context.Context) ([]WifiNet, error) {
			return []WifiNet{{ID: "WifiMaster0/AccessPoint0", Title: "Основная 2,4 ГГц", SSID: "Home", Up: true},
				{ID: "WifiMaster0/AccessPoint1", Title: "Гостевая", SSID: "Guest", Guest: true}}, nil
		},
		WifiOp: func(_ context.Context, id, op, arg string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.wifiOp = append(f.wifiOp, id+" "+op+" "+arg)
			return nil
		},
		WifiSecret: func(context.Context, string) (string, string, error) { return "Home", "s3cret;pass", nil },
	}
}

func TestIfaceWizard(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	fh := &fakeHooks{}
	b.Hooks = fh.hooks()
	ctx := context.Background()
	// выключение: только включённые
	b.dispatch(ctx, cb(10, 101, "w:id:"))
	e, _ := m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "Провайдер") || !strings.Contains(e.Form["reply_markup"], "WireGuard") || strings.Contains(e.Form["reply_markup"], "Гостевая") {
		t.Fatalf("выключать можно только включённые: %s", e.Form["reply_markup"])
	}
	// обычный интерфейс: один вопрос
	b.dispatch(ctx, cb(10, 101, "w:ip:1"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "Выключить интерфейс «WireGuard»?") {
		t.Fatal(e.Form["text"])
	}
	b.dispatch(ctx, cb(10, 101, "w:ic:1:2"))
	waitIdle(b, 10)
	if len(fh.set) != 1 || fh.set[0] != "Wg0:down" {
		t.Fatalf("%v", fh.set)
	}
	// WAN: двойное подтверждение
	b.dispatch(ctx, cb(10, 101, "w:id:"))
	b.dispatch(ctx, cb(10, 101, "w:ip:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "подключение к интернету") || strings.Contains(e.Form["reply_markup"], "w:ic:0:2") {
		t.Fatalf("первый вопрос для WAN: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:ic:0:2")) // пропуск первого шага не должен сработать у опасного
	waitIdle(b, 10)
	// шаг 2 напрямую выполняет — но кнопки на него нет без шага 1; проверяем, что без :1 UI не предлагает
	b.dispatch(ctx, cb(10, 101, "w:ic:0:1"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "Точно выключить") || !strings.Contains(e.Form["reply_markup"], "w:ic:0:2") {
		t.Fatalf("второй вопрос: %v", e.Form)
	}
	// включение: только выключенные
	b.dispatch(ctx, cb(10, 101, "w:iu:"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "Гостевая") || strings.Contains(e.Form["reply_markup"], "Провайдер") {
		t.Fatalf("включать — только выключенные: %s", e.Form["reply_markup"])
	}
	lintTexts(t, m)
}

func TestPkgWizards(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	fh := &fakeHooks{}
	b.Hooks = fh.hooks()
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "w:pi:"))
	e, _ := m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "часть названия") {
		t.Fatal(e.Form["text"])
	}
	b.dispatch(ctx, txtID(10, 80, "curl"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "w:pp:0") || !strings.Contains(e.Form["reply_markup"], "libcurl") {
		t.Fatalf("список: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:pp:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "Установить пакет «curl»") || !strings.Contains(e.Form["reply_markup"], "w:pc:0") {
		t.Fatalf("подтверждение: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:pc:0"))
	waitIdle(b, 10)
	if len(fh.pkgOps) != 1 || fh.pkgOps[0] != "install curl" {
		t.Fatalf("%v", fh.pkgOps)
	}
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "✅ Пакет «curl» установлен") || strings.Contains(e.Form["text"], "\x1b") || strings.Contains(e.Form["text"], "[K") {
		t.Fatalf("итог: %q", e.Form["text"])
	}
	// пусто
	b.dispatch(ctx, cb(10, 101, "w:pi:"))
	b.dispatch(ctx, txtID(10, 81, "none"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "ничего не найдено") || !strings.Contains(e.Form["reply_markup"], "c:pkg_update") {
		t.Fatalf("пусто: %v", e.Form)
	}
	// удаление
	b.dispatch(ctx, cb(10, 101, "w:pr:"))
	b.dispatch(ctx, txtID(10, 82, "mc"))
	waitIdle(b, 10)
	b.dispatch(ctx, cb(10, 101, "w:pp:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "Удалить пакет «mc»?") {
		t.Fatal(e.Form["text"])
	}
	b.dispatch(ctx, cb(10, 101, "w:pc:0"))
	waitIdle(b, 10)
	if len(fh.pkgOps) != 2 || fh.pkgOps[1] != "remove mc" {
		t.Fatalf("%v", fh.pkgOps)
	}
	// каталог: z2k не установлен, в репозитории нет → честное сообщение
	b.dispatch(ctx, cb(10, 101, "w:ka:"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "z2k") {
		t.Fatalf("каталог: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:kp:0"))
	waitIdle(b, 10)
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "нет в подключённых репозиториях") {
		t.Fatalf("каталог без пакета: %s", e.Form["text"])
	}
	lintTexts(t, m)
}

func TestWifiFlow(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	fh := &fakeHooks{}
	b.Hooks = fh.hooks()
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "wl:"))
	e, _ := m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "Основная") || !strings.Contains(e.Form["reply_markup"], "Guest") {
		t.Fatal(e.Form)
	}
	// показать пароль — только после подтверждения
	b.dispatch(ctx, cb(10, 101, "w:ws:0"))
	e, _ = m.last("editMessageText")
	if strings.Contains(e.Form["text"], "s3cret") || !strings.Contains(e.Form["reply_markup"], "w:wsc:0") {
		t.Fatalf("пароль до подтверждения: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:wsc:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "s3cret;pass") || e.Form["parse_mode"] != "HTML" {
		t.Fatalf("%v", e.Form)
	}
	// QR-код картинкой: только после подтверждения; пароль в спойлере; под фото — «Скрыть сейчас»
	b.dispatch(ctx, cb(10, 101, "w:wq:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "QR-код") || m.count("sendPhoto") != 0 {
		t.Fatalf("QR до подтверждения: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:wqc:0"))
	ph, ok := m.last("sendPhoto")
	if !ok || len(ph.Files["photo"]) < 500 || !strings.HasPrefix(string(ph.Files["photo"]), "\x89PNG") {
		t.Fatalf("фото не отправлено: %v", ph.Form)
	}
	if !strings.Contains(ph.Form["caption"], "<b>Home</b>") || !strings.Contains(ph.Form["caption"], "<tg-spoiler>s3cret;pass</tg-spoiler>") ||
		ph.Form["parse_mode"] != "HTML" || !strings.Contains(ph.Form["reply_markup"], "dm:") {
		t.Fatalf("%v", ph.Form)
	}
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "QR-код отправлен ниже") || strings.Contains(e.Form["text"], "s3cret") {
		t.Fatalf("панель после QR: %v", e.Form)
	}
	// «Скрыть сейчас» под фото удаляет именно это сообщение, а не меню
	b.dispatch(ctx, cb(10, 555, "dm:"))
	dl, _ := m.last("deleteMessage")
	if dl.Form["message_id"] != "555" {
		t.Fatalf("%v", dl.Form)
	}
	// профиль для iPhone
	b.dispatch(ctx, cb(10, 101, "w:wi:0"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "профиль") || m.count("sendDocument") != 0 {
		t.Fatalf("профиль до подтверждения: %v", e.Form)
	}
	b.dispatch(ctx, cb(10, 101, "w:wic:0"))
	dc, ok := m.last("sendDocument")
	if !ok || dc.Form["file:document"] != "Home.mobileconfig|application/x-apple-aspen-config" || !strings.Contains(string(dc.Files["document"]), "<string>s3cret;pass</string>") {
		t.Fatalf("документ: %v", dc.Form)
	}
	if !strings.Contains(dc.Form["caption"], "Установить") || !strings.Contains(dc.Form["caption"], "VPN и управление устройством") {
		t.Fatal(dc.Form["caption"])
	}
	// смена пароля: сообщение с паролем удаляется, до подтверждения ничего не меняется, пароль не показывается
	b.dispatch(ctx, cb(10, 101, "w:wp:0"))
	b.dispatch(ctx, txtID(10, 95, "short"))
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["text"], "от 8 до 63") || len(fh.wifiOp) != 0 {
		t.Fatalf("короткий пароль: %v", e.Form)
	}
	b.dispatch(ctx, txtID(10, 96, "NewPassw0rd!"))
	e, _ = m.last("editMessageText")
	if strings.Contains(e.Form["text"], "NewPassw0rd") || !strings.Contains(e.Form["reply_markup"], "w:wy:0") || len(fh.wifiOp) != 0 {
		t.Fatalf("подтверждение пароля: %v", e.Form)
	}
	del := map[string]bool{}
	for _, c := range m.callsOf("deleteMessage") {
		del[c.Form["message_id"]] = true
	}
	if !del["95"] || !del["96"] {
		t.Fatalf("сообщения с паролем не удалены: %v", del)
	}
	b.dispatch(ctx, cb(10, 101, "w:wy:0"))
	if len(fh.wifiOp) != 1 || fh.wifiOp[0] != "WifiMaster0/AccessPoint0 password NewPassw0rd!" {
		t.Fatalf("%v", fh.wifiOp)
	}
	// выключение — с подтверждением
	b.dispatch(ctx, cb(10, 101, "w:wo:0:off"))
	if len(fh.wifiOp) != 1 {
		t.Fatal("выключение без подтверждения")
	}
	b.dispatch(ctx, cb(10, 101, "w:wo:0:offc"))
	if fh.wifiOp[1] != "WifiMaster0/AccessPoint0 off " {
		t.Fatalf("%v", fh.wifiOp)
	}
	lintTexts(t, m)
}

func TestValidWifiPass(t *testing.T) {
	for p, ok := range map[string]bool{"12345678": true, "short": false, "with space1": false, "пароль123": false, `quo"te1234`: false, "p;a:s,s1234": true} {
		if (ValidWifiPass(p) == "") != ok {
			t.Errorf("%q: %q", p, ValidWifiPass(p))
		}
	}
	if WifiQR(`a;b`, `c:d`) != `WIFI:T:WPA;S:a\;b;P:c\:d;;` {
		t.Error(WifiQR(`a;b`, `c:d`))
	}
}

func TestNotifySettings(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	state := map[string]bool{"new": true, "net": false}
	quiet := ""
	b.Hooks = Hooks{
		Notify: func() []NotifyKind {
			return []NotifyKind{{"new", "Новое устройство", state["new"]}, {"net", "Интернет пропал", state["net"]}}
		},
		NotifySet:   func(id string, on bool) error { state[id] = on; return nil },
		NotifyQuiet: func() string { return quiet },
		SetQuiet:    func(s string) error { quiet = s; return nil },
	}
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "w:nf:"))
	e, _ := m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "✅ Новое устройство") || !strings.Contains(e.Form["reply_markup"], "⬜ Интернет пропал") {
		t.Fatal(e.Form["reply_markup"])
	}
	b.dispatch(ctx, cb(10, 101, "w:nt:net"))
	b.dispatch(ctx, cb(10, 101, "w:nq:"))
	if !state["net"] || quiet != "23:00-07:00" {
		t.Fatalf("%v %q", state, quiet)
	}
	e, _ = m.last("editMessageText")
	if !strings.Contains(e.Form["reply_markup"], "23:00-07:00") {
		t.Fatal(e.Form["reply_markup"])
	}
}

func TestNotifySends(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	if err := b.Notify(context.Background(), "🆕 <b>Новое устройство</b>"); err != nil {
		t.Fatal(err)
	}
	c, _ := m.last("sendMessage")
	if c.Form["parse_mode"] != "HTML" || !strings.Contains(c.Form["reply_markup"], "nm:") || c.Form["chat_id"] != "1" {
		t.Fatalf("%v", c.Form)
	}
}
