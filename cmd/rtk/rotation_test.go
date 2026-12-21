//go:build !no_remote

package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type silentRec struct {
	mu     sync.Mutex
	chats  []int64
	texts  []string
	keys   []string
	routes []string
}

func (s *silentRec) send(chat int64, key, route, t string) {
	s.mu.Lock()
	s.chats, s.texts, s.keys, s.routes = append(s.chats, chat), append(s.texts, t), append(s.keys, key), append(s.routes, route)
	s.mu.Unlock()
}

func (s *silentRec) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.texts) }

func withRot(t *testing.T) *silentRec {
	t.Helper()
	rec := &silentRec{}
	oldW, oldG := rotWindow, rotGrace
	rotWindow, rotGrace = 30*time.Millisecond, time.Hour
	setNoticeSender(rec.send, nil)
	t.Cleanup(func() { rotWindow, rotGrace = oldW, oldG; setNoticeSender(nil, nil) })
	return rec
}

func up(name, u string) linkView { return linkView{Name: name, URL: u, State: linkUp} }

func TestAccessRotationOneNotice(t *testing.T) {
	rec := withRot(t)
	var cur []linkView
	tr := newRotTracker(func() {
		postNotice(42, "rot:access:web", accessRoute("web"), rotHTML("Веб <интерфейс>", cur, directView{}))
	})
	defer tr.Stop()

	cur = []linkView{up("pinggy", "https://a1.example.com/?k=x"), up("localhost.run", "https://b1.example.com/?k=x")}
	tr.Observe(liveURLs(cur)) // старт
	tr.Observe(liveURLs(cur)) // без изменений
	time.Sleep(60 * time.Millisecond)
	if rec.count() != 0 {
		t.Fatalf("startup/unchanged notified: %v", rec.texts)
	}
	cur = []linkView{up("pinggy", "https://a2.example.com/?k=x"), {Name: "localhost.run", State: linkStarting}}
	tr.Observe(liveURLs(cur))
	cur = []linkView{up("pinggy", "https://a2.example.com/?k=x"), up("localhost.run", "https://b2.example.com/?k=x")}
	tr.Observe(liveURLs(cur))
	time.Sleep(80 * time.Millisecond)
	if rec.count() != 1 {
		t.Fatalf("want 1 silent message, got %d: %v", rec.count(), rec.texts)
	}
	txt := rec.texts[0]
	if rec.chats[0] != 42 || rec.keys[0] != "rot:access:web" || rec.routes[0] != "access_web" || !strings.HasPrefix(txt, "🔄 <b>Обновились ссылки</b> (Веб &lt;интерфейс&gt;)\n✅ <a") || strings.Contains(txt, "выше") || strings.Contains(txt, ":\n") ||
		!strings.Contains(txt, `✅ <a href="https://a2.example.com/?k=x">pinggy</a>`) ||
		!strings.Contains(txt, `✅ <a href="https://b2.example.com/?k=x">localhost.run</a>`) || strings.Contains(txt, "a1.example.com") {
		t.Fatalf("bad text: %q", txt)
	}
}

func TestDebugRotationText(t *testing.T) {
	st := debugState{Open: true, Chat: 7, HostFP: "SHA256:abc", Addrs: []debugAddr{
		{Name: "pinggy", URL: "https://x2.example.com/ws/tok"}, {Name: "pinggy-tcp", Host: "t.example.com", Port: 44601}}}
	txt := debugRotText(st)
	if !strings.HasPrefix(txt, "🔄 Адреса доступа для отладки обновились") ||
		!strings.Contains(txt, "debug connect https://x2.example.com/ws/tok") || !strings.Contains(txt, "ssh -p 44601 root@t.example.com") {
		t.Fatalf("bad text: %q", txt)
	}
	if debugRotText(debugState{Open: false}) != "" {
		t.Fatal("closed session must not notify")
	}
	k := debugAddrKeys(st.Addrs)
	if k["pinggy"] != "https://x2.example.com/ws/tok" || k["pinggy-tcp"] != "t.example.com:44601" {
		t.Fatalf("keys: %v", k)
	}
}
