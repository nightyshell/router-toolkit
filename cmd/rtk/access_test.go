//go:build !no_remote

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/tz"
)

func TestRenderAccess(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = tz.MSK
	exp := time.Date(2026, 12, 9, 9, 19, 0, 0, time.UTC)
	v := []linkView{
		{Name: "pinggy", URL: "https://a.pinggy.link/?k=K", State: linkUp, Limits: "60 минут"},
		{Name: "localhost.run", State: linkStarting},
		{Name: "serveo", State: linkFailed, Why: "адрес не получен"},
		{Name: "cloudflared", URL: "https://b.trycloudflare.com/?k=K", State: linkUp, Note: "только что создан"},
	}
	mid := renderAccess("Веб-интерфейс роутера", exp, true, v, false)
	for _, want := range []string{"до 12:19 МСК", "1. ✅ pinggy\nhttps://a.pinggy.link/?k=K", "2. ✅ cloudflared", "⏳ localhost.run — запускается", "❌ serveo — не поднялся: адрес не получен"} {
		if !strings.Contains(mid, want) {
			t.Fatalf("нет %q в:\n%s", want, mid)
		}
	}
	if strings.Contains(mid, "🔑") {
		t.Fatal("пояснение про ключ только в итоговом сообщении")
	}
	fin := renderAccess("Веб-интерфейс роутера", exp, true, v, true)
	if !strings.Contains(fin, "🔑") || !strings.Contains(fin, "• pinggy: 60 минут") || !strings.Contains(fin, "• cloudflared: только что создан") {
		t.Fatal(fin)
	}
	if !strings.Contains(renderAccess("x", exp, false, v, true), "remote.gate = false") {
		t.Fatal("нет предупреждения без ключа")
	}
	ex := renderAccess("x", exp, true, []linkView{
		{Name: "loca.lt", URL: "https://a.loca.lt/?k=K", State: linkUp, Extra: "Пароль туннеля (если сайт попросит): 1.2.3.4"},
		{Name: "bore.pub", URL: "http://bore.pub:123/?k=K", State: linkUp, Plain: true}}, true)
	for _, want := range []string{"🔐 Пароль туннеля (если сайт попросит): 1.2.3.4", "без шифрования (http)"} {
		if !strings.Contains(ex, want) {
			t.Fatalf("нет %q в:\n%s", want, ex)
		}
	}
	start := renderAccess("x", exp, true, []linkView{{Name: "pinggy", State: linkQueued}}, false)
	if !strings.HasPrefix(start, "⏳ Открываю доступ") || strings.Contains(start, "Действует") {
		t.Fatal(start)
	}
}

func TestSettled(t *testing.T) {
	a := &access{sem: make(chan struct{}, 2), Links: []*link{{State: linkUp}, {State: linkUp}, {State: linkQueued}}}
	a.sem <- struct{}{}
	a.sem <- struct{}{}
	if !a.settled() {
		t.Fatal("все места заняты работающими туннелями — запасные не ждём")
	}
	<-a.sem
	if a.settled() {
		t.Fatal("есть свободное место и ждущий туннель — запуск не закончен")
	}
	a.sem <- struct{}{}
	a.Links[0].State = linkStarting
	if a.settled() {
		t.Fatal("туннель ещё запускается")
	}
	a.Links[0].State = linkFailed
	a.Links[2].State = linkFailed
	if !a.settled() || a.upCount() != 1 {
		t.Fatal("все закончили")
	}
}

func TestRenderAccessRF(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	v := []linkView{
		{Name: "🇷🇺 CloudPub", RF: true, State: linkUp, URL: "https://a.cloudpub.ru/?k=x"},
		{Name: "srv.us", State: linkUp, URL: "https://b.srv.us/?k=x"},
	}
	s := renderAccess("Веб", exp, true, v, true)
	if !strings.Contains(s, "1. ✅ 🇷🇺 CloudPub — работает из РФ") || strings.Contains(s, "Подключите CloudPub") {
		t.Fatal(s)
	}
	s = renderAccess("Веб", exp, true, v[1:], true)
	if !strings.Contains(s, "Подключите CloudPub") {
		t.Fatal(s)
	}
}
