//go:build !no_tgbot && !no_router

package main

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

func TestDDNSHooksCommandsAndSecretRedaction(t *testing.T) {
	cfg := "dyndns profile home\n    type noip\n    domain home.example.com\n!\ninterface ISP\n    dyndns profile home\n!\n"
	var got [][]string
	oc, or, on, ow := ddnsConfig, ddnsRCI, ddnsNdmc, ddnsWAN
	defer func() { ddnsConfig, ddnsRCI, ddnsNdmc, ddnsWAN = oc, or, on, ow }()
	ddnsConfig = func(context.Context) (string, error) { return cfg, nil }
	ddnsRCI = func() []byte { return []byte(`[{"profile":"home","status":"updated"}]`) }
	ddnsWAN = func(context.Context, *core.Env) string { return "ISP" }
	fail := false
	ddnsNdmc = func(_ context.Context, c []string) (string, error) {
		got = append(got, c)
		if fail {
			return "Command::Base error: password TopSecret1 rejected", errors.New("exit 1")
		}
		return "Core::Configurator: Done.", nil
	}
	var h tgbot.Hooks
	fillDDNSHooks(&h, nil)
	ctx := context.Background()
	l, err := h.DDNSList(ctx)
	if err != nil || len(l) != 1 || !l[0].Enabled || l[0].Status != "updated" {
		t.Fatalf("%+v %v", l, err)
	}
	if err := h.DDNSToggle(ctx, "home", false); err != nil {
		t.Fatal(err)
	}
	if err := h.DDNSUpdate(ctx, "home"); err != nil {
		t.Fatal(err)
	}
	if err := h.DDNSDelete(ctx, "home"); err != nil {
		t.Fatal(err)
	}
	fail = true
	_, err = h.DDNSAdd(ctx, tgbot.DDNSNew{Type: "noip", Domain: "new.example.com", Username: "u", Password: "TopSecret1"})
	if err == nil || strings.Contains(err.Error(), "TopSecret1") {
		t.Fatalf("секрет в ошибке: %v", err)
	}
	j := func(c []string) string { return strings.Join(c, "|") }
	want := []string{
		"interface ISP|no dyndns profile|exit|system configuration save",
		"interface ISP|dyndns update|exit",
		"interface ISP|no dyndns profile|exit|no dyndns profile home|system configuration save",
		"dyndns profile new_example_com|type noip|domain new.example.com|username u|password TopSecret1|exit|interface ISP|dyndns profile new_example_com|exit|system configuration save",
	}
	if len(got) != len(want) {
		t.Fatalf("вызовы: %v", got)
	}
	for i := range want {
		if j(got[i]) != want[i] {
			t.Fatalf("#%d: %s\nwant %s", i, j(got[i]), want[i])
		}
		for _, c := range got[i] {
			if strings.Contains(c, "/rci/parse") {
				t.Fatal("rci/parse")
			}
		}
	}
}

func TestIPStatusLineRenderAndCache(t *testing.T) {
	oc := ipStatusCheck
	defer func() {
		ipStatusCheck = oc
		ipStMu.Lock()
		ipStLine, ipStAt = "", ipStAt.AddDate(-1, 0, 0)
		ipStMu.Unlock()
	}()
	ipStMu.Lock()
	ipStLine = ""
	ipStMu.Unlock()
	n := 0
	ipStatusCheck = func(context.Context, *core.Env) (ipcheck.Result, error) {
		n++
		return ipcheck.Result{White: true, WAN: netip.MustParseAddr("203.0.113.5"), External: netip.MustParseAddr("203.0.113.5")}, nil
	}
	l := ipStatusLine(context.Background(), nil)
	if l != "🟢 IP: белый (публичный) — можно открыть порт на WAN\nWAN 203.0.113.5 · снаружи 203.0.113.5" {
		t.Fatal(l)
	}
	ipStatusLine(context.Background(), nil)
	if n != 1 {
		t.Fatalf("кеш не сработал: %d проверок", n)
	}
	g := renderIPStatus(ipcheck.Result{WAN: netip.MustParseAddr("100.64.0.2")})
	if !strings.HasPrefix(g, "🟠 IP: серый") || !strings.Contains(g, "внешний IP не получен") {
		t.Fatal(g)
	}
}

func TestDomainMenuRenameAndNoIPButton(t *testing.T) {
	if menu.Domain != "🌍 Доменное имя и доступ" || menu.Resolve("🌍 Доменное имя") != menu.Domain {
		t.Fatal("переименование/алиас")
	}
	for _, name := range []string{"ip", "ddns"} {
		c, err := core.Find("netrules", name)
		if err != nil {
			t.Fatal(err)
		}
		if c.TG {
			t.Fatalf("netrules %s не должна быть отдельной кнопкой в боте", name)
		}
	}
}

func TestDDNSShowCombinations(t *testing.T) {
	oo := ddnsOriginal
	defer func() {
		ddnsOriginal = oo
		ipStMu.Lock()
		ipStKnown, ipStWhite = false, false
		ipStMu.Unlock()
	}()
	cases := []struct {
		name                   string
		white, known, original bool
		profiles               int
		want                   bool
	}{
		{"серый + не оригинал + нет профилей", false, true, false, 0, false},
		{"белый + не оригинал", true, true, false, 0, true},
		{"серый + оригинал", false, true, true, 0, true},
		{"серый + не оригинал + есть профиль", false, true, false, 1, true},
		{"тип IP ещё неизвестен", false, false, false, 0, true},
	}
	var h tgbot.Hooks
	fillDDNSHooks(&h, nil)
	for _, c := range cases {
		ipStMu.Lock()
		ipStKnown, ipStWhite = c.known, c.white
		ipStMu.Unlock()
		orig := c.original
		ddnsOriginal = func(*core.Env) bool { return orig }
		if got := h.DDNSShow(context.Background(), c.profiles); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
