package tgbot

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

type fakeDDNS struct {
	mu    sync.Mutex
	list  []DDNSProfile
	calls []string
	added DDNSNew
}

func (f *fakeDDNS) hooks(h *Hooks) {
	h.DDNSList = func(context.Context) ([]DDNSProfile, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return append([]DDNSProfile(nil), f.list...), nil
	}
	h.DDNSToggle = func(_ context.Context, n string, on bool) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, map[bool]string{true: "on ", false: "off "}[on]+n)
		for i := range f.list {
			if f.list[i].Name == n {
				f.list[i].Enabled = on
			}
		}
		return nil
	}
	h.DDNSUpdate = func(_ context.Context, n string) error {
		f.mu.Lock()
		f.calls = append(f.calls, "up "+n)
		f.mu.Unlock()
		return nil
	}
	h.DDNSDelete = func(_ context.Context, n string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "del "+n)
		f.list = nil
		return nil
	}
	h.DDNSAdd = func(_ context.Context, p DDNSNew) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.added = p
		f.list = append(f.list, DDNSProfile{Name: "home_example_com", Provider: p.Type, Domain: p.Domain, Enabled: true})
		return "home_example_com", nil
	}
}

func TestDomainSectionHeaderAndAlias(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	f := &fakeDDNS{list: []DDNSProfile{{Name: "main", Provider: "noip", Domain: "home.example.com", Status: "updated", Enabled: true}}}
	b.Hooks = Hooks{IPStatus: func(context.Context) string {
		return "🟠 IP: серый (CGNAT / за NAT)\nWAN 100.64.0.2 · снаружи 203.0.113.9"
	}}
	f.hooks(&b.Hooks)
	ctx := context.Background()
	b.dispatch(ctx, cb(10, 101, "m:🌍 Доменное имя")) // старая кнопка
	c, _ := m.last("editMessageText")
	tx := c.Form["text"]
	for _, want := range []string{"🌍 Доменное имя и доступ", "🟠 IP: серый", "WAN 100.64.0.2", "DDNS: ✅ home.example.com (updated)"} {
		if !strings.Contains(tx, want) {
			t.Fatalf("нет %q в:\n%s", want, tx)
		}
	}
	kb := c.Form["reply_markup"]
	if strings.Contains(kb, "Белый / серый IP") || !strings.Contains(kb, `"dd:"`) {
		t.Fatalf("кнопки: %s", kb)
	}
}

func TestDomainHeaderSlowIPDoesNotBlock(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	old := ipStatusWait
	ipStatusWait = 50 * time.Millisecond
	defer func() { ipStatusWait = old }()
	b.Hooks = Hooks{IPStatus: func(ctx context.Context) string { time.Sleep(time.Second); return "late" }}
	start := time.Now()
	h, _ := b.sectionHeader(context.Background(), menu.Domain, "T")
	if time.Since(start) > 500*time.Millisecond || !strings.Contains(h, "ещё проверяется") {
		t.Fatalf("%v %q", time.Since(start), h)
	}
	if got := ddnsSummary(nil); got != "DDNS: не настроены" {
		t.Fatal(got)
	}
}

func TestDDNSManageFlow(t *testing.T) {
	m := newMock(t)
	b := newTestBot(t, m)
	f := &fakeDDNS{list: []DDNSProfile{{Name: "main", Provider: "noip", Domain: "home.example.com", Enabled: true, Ifaces: []string{"ISP"}}}}
	f.hooks(&b.Hooks)
	ctx := context.Background()

	b.dispatch(ctx, cb(10, 101, "dd:"))
	c, _ := m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "• main — ✅ включён") || !strings.Contains(c.Form["reply_markup"], "dd:off:main") ||
		!strings.Contains(c.Form["reply_markup"], "dd:up:main") || !strings.Contains(c.Form["reply_markup"], "dd:del:main") || !strings.Contains(c.Form["reply_markup"], "dd:add:") {
		t.Fatalf("экран: %v", c.Form)
	}
	b.dispatch(ctx, cb(10, 101, "dd:off:main"))
	waitIdle(b, 10)
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "выключен") || !strings.Contains(c.Form["reply_markup"], "dd:on:main") {
		t.Fatalf("после выключения: %v", c.Form)
	}
	b.dispatch(ctx, cb(10, 101, "dd:up:main"))
	waitIdle(b, 10)
	b.dispatch(ctx, cb(10, 101, "dd:del:main"))
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["reply_markup"], "dd:dely:main") {
		t.Fatalf("нет подтверждения удаления: %v", c.Form)
	}
	if strings.Contains(strings.Join(f.calls, ","), "del") {
		t.Fatal("удаление без подтверждения")
	}
	b.dispatch(ctx, cb(10, 101, "dd:dely:main"))
	waitIdle(b, 10)
	if got := strings.Join(f.calls, ","); got != "off main,up main,del main" {
		t.Fatalf("вызовы: %s", got)
	}

	// добавление: сообщение с паролем удаляется, пароль не попадает в ответы бота
	b.dispatch(ctx, cb(10, 101, "dd:add:"))
	b.dispatch(ctx, cb(10, 101, "dd:at:noip"))
	b.dispatch(ctx, txtID(10, 95, "home.example.com\nuser@example.com\nS3cr3t-pass"))
	waitIdle(b, 10)
	if f.added.Password != "S3cr3t-pass" || f.added.Domain != "home.example.com" || f.added.Username != "user@example.com" || f.added.Type != "noip" {
		t.Fatalf("added: %+v", f.added)
	}
	del := false
	for _, x := range m.all() {
		if strings.HasSuffix(x.Method, "deleteMessage") && x.Form["message_id"] == "95" {
			del = true
		}
		if strings.Contains(x.Form["text"], "S3cr3t-pass") {
			t.Fatalf("пароль в ответе бота: %v", x.Form)
		}
	}
	if !del {
		t.Fatal("сообщение с паролем не удалено")
	}
	c, _ = m.last("editMessageText")
	if !strings.Contains(c.Form["text"], "✅ Профиль «home_example_com» создан") {
		t.Fatal(c.Form["text"])
	}
}

func TestParseDDNSInput(t *testing.T) {
	if n, err := parseDDNSInput("duckdns", "a.example.com\n tok "); err != nil || n.Password != "tok" || n.Username != "" {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := parseDDNSInput("noip", "a.example.com\nuser"); err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if n, err := parseDDNSInput("custom", "a.example.com\n-\np\nhttps://u.example.com/x"); err != nil || n.Username != "" || n.URL == "" {
		t.Fatalf("%+v %v", n, err)
	}
}

func TestDomainHidesDDNSWhenUseless(t *testing.T) {
	for _, show := range []bool{false, true} {
		m := newMock(t)
		b := newTestBot(t, m)
		f := &fakeDDNS{}
		b.Hooks = Hooks{IPStatus: func(context.Context) string { return "🟠 IP: серый (CGNAT / за NAT)" }}
		f.hooks(&b.Hooks)
		var gotN = -1
		b.Hooks.DDNSShow = func(_ context.Context, n int) bool { gotN = n; return show }
		b.dispatch(context.Background(), cb(10, 101, "m:"+menu.Domain))
		c, _ := m.last("editMessageText")
		hasBtn := strings.Contains(c.Form["reply_markup"], `"dd:"`)
		hasLine := strings.Contains(c.Form["text"], "DDNS:")
		if hasBtn != show || hasLine != show || gotN != 0 || !strings.Contains(c.Form["text"], "IP: серый") {
			t.Fatalf("show=%v: кнопка=%v строка=%v n=%d\n%s", show, hasBtn, hasLine, gotN, c.Form["text"])
		}
	}
}
