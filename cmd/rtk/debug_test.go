package main

import (
	"strings"
	"testing"
	"time"
)

func TestDebugText(t *testing.T) {
	if !strings.Contains(debugText(debugState{}), "закрыт") {
		t.Fatal("закрытая сессия")
	}
	st := debugState{Open: true, Opened: time.Now(), Expiry: time.Now().Add(time.Hour), HostFP: "SHA256:host",
		Addrs: []debugAddr{{Name: "pinggy", Host: "abc.a.free.pinggy.link", Port: 40123}, {Name: "cloudflared", Host: "x-y.trycloudflare.com"},
			{Name: "https-loca.lt", URL: "https://abc.loca.lt/ws/tok123"}}}
	s := debugText(st)
	for _, w := range []string{"ssh -p 40123 root@abc.a.free.pinggy.link", "cloudflared access ssh --hostname %h", "x-y.trycloudflare.com",
		"SHA256:host", "/rci/parse", "AGENTS.md",
		"ProxyCommand='/tmp/rtk debug connect https://abc.loca.lt/ws/tok123'", "releases/download/", "rtk-linux-$(uname -m", "✅ loca.lt (HTTPS)", "Через HTTPS"} {
		if !strings.Contains(s, w) {
			t.Errorf("нет %q в:\n%s", w, s)
		}
	}
}

func TestDebugClientURL(t *testing.T) {
	old := version
	defer func() { version = old }()
	for in, want := range map[string]string{"v0.1.14-dev": "v0.1.14-dev", "v0.1.14-dev-3-gabc123": "v0.1.14-dev", "dev": "v0.1.14-dev"} {
		version = in
		if u := debugClientURL(); !strings.Contains(u, "/download/"+want+"/rtk-linux-") {
			t.Errorf("%s: %s", in, u)
		}
	}
}

func TestDebugTextFitsTelegram(t *testing.T) {
	st := debugState{Open: true, HostFP: "SHA256:fq7Q/xyvM2bRZZq63PM1o3YdQC8keZhv2BmDpEDKurQ", Local: 40000}
	for _, n := range []string{"https-cloudpub", "https-loca.lt", "https-pinggy", "https-localhost.run", "https-cloudflared"} {
		st.Addrs = append(st.Addrs, debugAddr{Name: n, URL: "https://some-long-generated-name-1234.example-tunnel-domain.link/ws/1d429a3c8359959ba26d0013"})
	}
	st.Addrs = append(st.Addrs, debugAddr{Name: "pinggy", Host: "xnblm-1-2-3-4.run.pinggy-free.link", Port: 32853},
		debugAddr{Name: "cloudflared", Host: "alert-discount-fate-actors.trycloudflare.com"}, debugAddr{Name: "bore.pub", Host: "bore.pub", Port: 41234})
	s := debugText(st)
	if n := len([]rune(s)); n > debugMaxText || !strings.Contains(s, "/rci/parse") || strings.Count(s, "debug connect") != 5 || strings.Count(s, "curl ") != 1 {
		t.Fatalf("длина %d:\n%s", n, s)
	}
}

func TestDebugLoginNotesAggregate(t *testing.T) {
	d := t.TempDir()
	oldS, oldK := debugStatePath, debugKeysPath
	debugStatePath, debugKeysPath = d+"/st.json", d+"/keys"
	defer func() { debugStatePath, debugKeysPath = oldS, oldK; setDebugBot(nil, nil) }()
	var got [][3]string
	setDebugBot(nil, func(k, r, s string) { got = append(got, [3]string{k, r, s}) })
	dbgLogins = map[string]*debugLoginNote{}
	for i := 0; i < 3; i++ {
		debugOnLogin("root", "SHA256:aaa", "через loca.lt (HTTPS), адрес выхода 192.0.2.4")
	}
	debugOnLogin("root", "SHA256:bbb", "через CloudPub (HTTPS), адрес выхода 192.0.2.8")
	if len(got) != 4 || !strings.Contains(got[2][2], "входов: 3") || !strings.Contains(got[2][2], "через loca.lt") ||
		!strings.Contains(got[3][2], "Вход в доступ") || !strings.Contains(got[3][2], "↗️") || strings.Contains(got[3][2], "«⚙️ Управление»") {
		t.Fatalf("новости: %q", got)
	}
	for _, g := range got {
		if g[0] != "dbg:login" || g[1] != "debug" {
			t.Fatalf("тема/экран: %q", g)
		}
	}
	// через 30 минут — счёт заново
	dbgLogins["SHA256:aaa"].sentAt = time.Now().Add(-31 * time.Minute)
	debugOnLogin("root", "SHA256:aaa", "x")
	if !strings.Contains(got[4][2], "Вход в доступ") {
		t.Fatalf("после 30 минут: %q", got[4][2])
	}
}

func TestDebugTextCollapsesFailures(t *testing.T) {
	st := debugState{Open: true, Pending: []string{"❌ bore.pub (TCP): сервис недоступен — повторю позже", "❌ cloudflared (HTTPS): x — повторю позже", "❌ cloudflared (ssh://): y — повторю позже", "⏳ pinggy (TCP): поднимается…"},
		Addrs: []debugAddr{{Name: "https-cloudpub", URL: "https://a.cloudpub.ru/ws/t"}}}
	s := debugText(st)
	if !strings.Contains(s, "❌ Не поднялись (повторяю): bore.pub (TCP), cloudflared (HTTPS), cloudflared (ssh://)") || !strings.Contains(s, "⏳ Поднимаются: pinggy (TCP)") ||
		strings.Contains(s, "сервис недоступен") {
		t.Fatal(s)
	}
}

func TestSessionButtonsHaveMenu(t *testing.T) {
	has := func(b [][][2]string, data string) bool {
		for _, r := range b {
			for _, x := range r {
				if x[1] == data {
					return true
				}
			}
		}
		return false
	}
	if !has(debugButtons(), "nm:") { // кнопки доступа — в access_menu_test.go (без no_remote)
		t.Fatal("под сообщением сессии/доступа нет кнопки «🏠 Меню»")
	}
}
