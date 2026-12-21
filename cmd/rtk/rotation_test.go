//go:build !no_remote

package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type silentRec struct {
	mu    sync.Mutex
	chats []int64
	texts []string
	btns  [][][][2]string
	html  []bool
}

func (s *silentRec) send(chat int64, t string, b [][][2]string, h bool) error {
	s.mu.Lock()
	s.chats, s.texts, s.btns, s.html = append(s.chats, chat), append(s.texts, t), append(s.btns, b), append(s.html, h)
	s.mu.Unlock()
	return nil
}

func (s *silentRec) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.texts) }

func withRot(t *testing.T) *silentRec {
	t.Helper()
	rec := &silentRec{}
	oldW, oldG := rotWindow, rotGrace
	rotWindow, rotGrace = 30*time.Millisecond, time.Hour
	setSilentSender(rec.send)
	t.Cleanup(func() { rotWindow, rotGrace = oldW, oldG; setSilentSender(nil) })
	return rec
}

func up(name, u string) linkView { return linkView{Name: name, URL: u, State: linkUp} }

func TestAccessRotationOneSilentMessage(t *testing.T) {
	rec := withRot(t)
	var cur []linkView
	tr := newRotTracker(func() {
		sendSilent("доступ", 42, rotHTML("Веб <интерфейс>", cur, directView{}), nil, true)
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
	if rec.chats[0] != 42 || !rec.html[0] || !strings.HasPrefix(txt, "🔄 <b>Адреса туннелей обновились</b> (Веб &lt;интерфейс&gt;)") ||
		!strings.Contains(txt, `✅ <a href="https://a2.example.com/?k=x">pinggy</a>`) ||
		!strings.Contains(txt, `✅ <a href="https://b2.example.com/?k=x">localhost.run</a>`) || strings.Contains(txt, "a1.example.com") {
		t.Fatalf("bad text: %q", txt)
	}
	if len(rec.btns[0]) != 0 {
		t.Fatalf("кнопки-ссылки не нужны (только «🏠 Меню», её добавляет бот): %v", rec.btns[0])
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
