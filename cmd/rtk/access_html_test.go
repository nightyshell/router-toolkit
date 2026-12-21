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
		{Name: "🇷🇺 CloudPub", RF: true, State: linkUp, URL: "https://a.example.com/?k=K&x=1"},
		{Name: "pinggy", State: linkUp, URL: "https://c.example.com/?k=K", Limits: "60 минут"},
		{Name: "loca.lt", State: linkUp, URL: "https://d.example.com/?k=K", Extra: "Пароль туннеля (если сайт попросит): 192.0.2.1"},
		{Name: "serveo", State: linkFailed, Why: "HTTP 503 <!DOCTYPE html><title>Service Unavailable</title>", Retry: "повтор через 3 мин"},
		{Name: "bore.pub", State: linkFailed, Why: "a < b & c"},
		{Name: "localhost.run", State: linkStarting},
	}
	s := renderAccessHTML("Веб & <app>", exp, true, v, true, directView{})
	wellFormed(t, s)
	for _, want := range []string{"✅ <b>Доступ открыт: Веб &amp; &lt;app&gt;</b>", "Откройте любую ссылку ниже. Из РФ — 🇷🇺 CloudPub",
		"✅ <a href=\"https://a.example.com/?k=K&amp;x=1\">🇷🇺 CloudPub — работает из РФ</a>",
		"✅ <a href=\"https://b.example.com/?k=K\">srv.us</a>", "✅ <a href=\"https://c.example.com/?k=K\">pinggy</a>",
		"✅ <a href=\"https://d.example.com/?k=K\">loca.lt</a>\n🔐 Пароль loca.lt: <code>192.0.2.1</code>",
		"<blockquote expandable>", "❌ serveo — не поднялся: HTTP 503 Service Unavailable (повтор через 3 мин)",
		"❌ bore.pub — не поднялся: a &lt; b &amp; c", "Особенности:", "• pinggy: 60 минут", "🔑", "</blockquote>"} {
		if !strings.Contains(s, want) {
			t.Fatalf("нет %q в:\n%s", want, s)
		}
	}
	if strings.Contains(s, "DOCTYPE") || strings.Contains(s, ">https://") {
		t.Fatalf("сырые адреса и HTML ошибки не должны попадать в текст:\n%s", s)
	}
	head := s[:strings.Index(s, "<blockquote")]
	if strings.Contains(head, "serveo") || strings.Contains(head, "Особенности") {
		t.Fatalf("подробности должны быть в свёрнутой цитате:\n%s", head)
	}
	if strings.Index(s, "CloudPub — работает") > strings.Index(s, ">srv.us<") {
		t.Fatal("CloudPub — первой ссылкой")
	}
	d := renderAccessHTML("x", exp, true, v[:1], true, directView{URL: "http://198.51.100.7:8443/?k=K"})
	wellFormed(t, d)
	if !strings.Contains(d, "✅ <a href=\"http://198.51.100.7:8443/?k=K\">🏠 Прямой доступ (белый IP)</a>") {
		t.Fatal(d)
	}

	mid := renderAccessHTML("x", exp, true, v[:1], false, directView{})
	wellFormed(t, mid)
	start := renderAccessHTML("x", exp, true, []linkView{{Name: "pinggy", State: linkQueued}, {Name: "srv.us", State: linkStarting}}, false, directView{})
	wellFormed(t, start)
	if !strings.HasPrefix(start, "⏳ <b>Открываю доступ: x…</b>") || !strings.Contains(start, "Готово ссылок: 0 из 2") {
		t.Fatal(start)
	}
}

func TestLinkLinesNonWebAndPlain(t *testing.T) {
	v := []linkView{{Name: "tcp", State: linkUp, URL: "tcp://bore.example.com:1234"}, {Name: "bore.pub", State: linkUp, Plain: true, URL: "http://e.example.com/"}}
	l := linkLines(v, directView{})
	if !strings.Contains(l, "✅ tcp: <code>tcp://bore.example.com:1234</code>") || !strings.Contains(l, `✅ <a href="http://e.example.com/">bore.pub (http)</a>`) {
		t.Fatal(l)
	}
}

func TestAccessKeyboardOnlyControls(t *testing.T) {
	for _, r := range accessButtons("web") {
		for _, b := range r {
			if strings.HasPrefix(b[1], "url:") {
				t.Fatalf("кнопка-ссылка в клавиатуре: %v", b)
			}
		}
	}
}
