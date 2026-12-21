//go:build !no_remote

package main

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"time"
)

// wellFormed — Telegram-HTML без незакрытых тегов и сырых «<», «&» (проверка через XML-разбор).
func wellFormed(t *testing.T, s string) {
	t.Helper()
	x := strings.ReplaceAll(s, "<blockquote expandable>", "<blockquote>")
	d := xml.NewDecoder(strings.NewReader("<r>" + x + "</r>"))
	d.Strict = true
	for {
		_, err := d.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("невалидный HTML: %v\n%s", err, s)
		}
	}
}

func TestShortErrCollapsesHTML(t *testing.T) {
	cases := map[string]string{
		"HTTP 503 <!DOCTYPE html><html><head><title>503 Service Unavailable</title></head><body>x</body></html>": "HTTP 503 Service Unavailable",
		"HTTP 502 <html><body><h1>oops</h1></body></html>":                                                       "HTTP 502 Bad Gateway",
		"адрес не получен":                                                                                       "адрес не получен",
	}
	for in, want := range cases {
		if got := shortErr(in); got != want {
			t.Errorf("shortErr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderAccessHTML(t *testing.T) {
	exp := time.Now().Add(time.Hour)
	v := []linkView{
		{Name: "srv.us", State: linkUp, URL: "https://b.example.com/?k=K", Limits: "без лимита"},
		{Name: "🇷🇺 CloudPub", RF: true, State: linkUp, URL: "https://a.example.com/?k=K"},
		{Name: "pinggy", State: linkUp, URL: "https://c.example.com/?k=K", Limits: "60 минут"},
		{Name: "loca.lt", State: linkUp, URL: "https://d.example.com/?k=K", Extra: "Пароль туннеля (если сайт попросит): 192.0.2.1"},
		{Name: "serveo", State: linkFailed, Why: "HTTP 503 <!DOCTYPE html><title>Service Unavailable</title>", Retry: "повтор через 3 мин"},
		{Name: "bore.pub", State: linkFailed, Why: "a < b & c"},
		{Name: "localhost.run", State: linkStarting},
	}
	s := renderAccessHTML("Веб & <app>", exp, true, v, true, directView{})
	wellFormed(t, s)
	for _, want := range []string{"✅ <b>Доступ открыт: Веб &amp; &lt;app&gt;</b>", "Нажмите кнопку ниже. Из РФ используйте 🇷🇺 CloudPub",
		"🔐 Пароль loca.lt: <code>192.0.2.1</code>", "<blockquote expandable>", "❌ serveo — не поднялся: HTTP 503 Service Unavailable (повтор через 3 мин)",
		"❌ bore.pub — не поднялся: a &lt; b &amp; c", "Особенности:", "• pinggy: 60 минут", "🔑", "</blockquote>"} {
		if !strings.Contains(s, want) {
			t.Fatalf("нет %q в:\n%s", want, s)
		}
	}
	if strings.Contains(s, "example.com") || strings.Contains(s, "DOCTYPE") {
		t.Fatalf("ссылки должны быть кнопками, а HTML ошибки — свёрнут:\n%s", s)
	}
	head := s[:strings.Index(s, "<blockquote")]
	if strings.Contains(head, "serveo") || strings.Contains(head, "Особенности") {
		t.Fatalf("подробности должны быть в свёрнутой цитате:\n%s", head)
	}

	rows := append(accessLinkRows(v, "http://198.51.100.7:8443/?k=K"), accessButtons("web")...)
	if len(rows[0]) != 1 || rows[0][0] != [2]string{"🇷🇺 CloudPub — из РФ", "url:https://a.example.com/?k=K"} {
		t.Fatalf("CloudPub — первым во всю ширину: %v", rows[0])
	}
	if len(rows[1]) != 2 || rows[1][0][0] != "🌐 srv.us" || rows[1][1][0] != "🌐 pinggy" || len(rows[2]) != 1 || rows[2][0][0] != "🌐 loca.lt" {
		t.Fatalf("остальные по две в ряд: %v", rows[1:3])
	}
	if rows[3][0][1] != "url:http://198.51.100.7:8443/?k=K" || !strings.HasPrefix(rows[4][0][1], "ar:") {
		t.Fatalf("прямой доступ, затем кнопки управления: %v", rows[3:])
	}

	mid := renderAccessHTML("x", exp, true, v[:1], false, directView{})
	wellFormed(t, mid)
	start := renderAccessHTML("x", exp, true, []linkView{{Name: "pinggy", State: linkQueued}, {Name: "srv.us", State: linkStarting}}, false, directView{})
	wellFormed(t, start)
	if !strings.HasPrefix(start, "⏳ <b>Открываю доступ: x…</b>") || !strings.Contains(start, "Готово ссылок: 0 из 2") {
		t.Fatal(start)
	}
}

func TestAccessLinkRowsSkipsNonWeb(t *testing.T) {
	v := []linkView{{Name: "tcp", State: linkUp, URL: "tcp://bore.example.com:1234"}, {Name: "ok", State: linkUp, URL: "https://e.example.com/"}}
	rows := accessLinkRows(v, "http://<внешний IP>:80/")
	if len(rows) != 1 || rows[0][0][1] != "url:https://e.example.com/" {
		t.Fatalf("%v", rows)
	}
	if p := passLines(v); !strings.Contains(p, "<code>tcp://bore.example.com:1234</code>") {
		t.Fatal(p)
	}
}
