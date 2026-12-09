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
		Addrs: []debugAddr{{Name: "pinggy", Host: "abc.a.free.pinggy.link", Port: 40123}, {Name: "cloudflared", Host: "x-y.trycloudflare.com"}}}
	s := debugText(st)
	for _, w := range []string{"ssh -p 40123 root@abc.a.free.pinggy.link", "cloudflared access ssh --hostname %h", "x-y.trycloudflare.com",
		"SHA256:host", "/rci/parse", "AGENTS.md"} {
		if !strings.Contains(s, w) {
			t.Errorf("нет %q в:\n%s", w, s)
		}
	}
}
