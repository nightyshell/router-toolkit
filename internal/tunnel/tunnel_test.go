package tunnel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Строки — реальный вывод клиентов на роутере (v0.1.7-dev), см. docs/ARCHITECTURE.md.
func TestFindURL(t *testing.T) {
	cases := []struct{ id, line, want string }{
		{"localhost.run", "1c613b08aca5c6.app.lhr.life tunneled with tls termination, https://1c613b08aca5c6.app.lhr.life", "https://1c613b08aca5c6.app.lhr.life"},
		{"localhost.run", "To set up and manage custom domains go to https://admin.localhost.run/", ""},
		{"localhost.run", "https://localhost.run/docs/", ""},
		{"pinggy", "Your tunnel will expire in 60 minutes. Upgrade to Pinggy Pro to get unrestricted tunnels. https://dashboard.pinggy.io", ""},
		{"pinggy", "https://fkjmh-195-133-255-210.run.pinggy-free.link", "https://fkjmh-195-133-255-210.run.pinggy-free.link"},
		{"pinggy", "https://nseos-195-133-255-210.free.pinggy.net", "https://nseos-195-133-255-210.free.pinggy.net"},
		{"serveo", "Forwarding HTTP traffic from https://ea2e1f9de7d331c7-195-133-255-210.serveousercontent.com", "https://ea2e1f9de7d331c7-195-133-255-210.serveousercontent.com"},
		{"serveo", "Tip (1): Add your SSH key ... https://console.serveo.net/settings?n=1", ""},
		{"cloudflared", "2026-12-09T08:12:14Z INF |  https://they-operational-richard-farmer.trycloudflare.com    |", "https://they-operational-richard-farmer.trycloudflare.com"},
		{"cloudflared", "Requesting new quick Tunnel on trycloudflare.com...", ""},
		{"cloudflared", "failed to request quick Tunnel: Post \"https://api.trycloudflare.com/tunnel\"", ""},
	}
	for _, c := range cases {
		p, ok := Find(c.id)
		if !ok {
			t.Fatal(c.id)
		}
		if g := FindURL(p, c.line); g != c.want {
			t.Errorf("%s: %q → %q, want %q", c.id, c.line, g, c.want)
		}
	}
}

func TestCommandSSH(t *testing.T) {
	orig := lookPath
	defer func() { lookPath = orig }()
	lookPath = func(f string) (string, error) {
		if f == "dbclient" {
			return "/opt/bin/dbclient", nil
		}
		return "", errors.New("нет")
	}
	p, _ := Find("pinggy")
	bin, args, err := p.Command(8080)
	if err != nil || bin != "dbclient" || !strings.Contains(strings.Join(args, " "), "-y -y") || !strings.Contains(strings.Join(args, " "), "-p 443") {
		t.Fatal(bin, args, err)
	}
	lookPath = func(string) (string, error) { return "", errors.New("нет") }
	if _, _, err := p.Command(8080); err == nil || !strings.Contains(err.Error(), "openssh-client") {
		t.Fatal(err)
	}
	c, _ := Find("cloudflared")
	if _, _, err := c.Command(1); err == nil {
		t.Fatal("cloudflared без бинарника")
	}
	lookPath = func(string) (string, error) { return "/opt/bin/cloudflared", nil }
	_, args, _ = c.Command(1)
	j := strings.Join(args, " ")
	if !strings.Contains(j, "--protocol http2") || !strings.Contains(j, "--edge-ip-version 4") || !strings.Contains(j, "--metrics 127.0.0.1:") {
		t.Fatal(j)
	}
}

func TestProbe(t *testing.T) {
	code := 502
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
	defer srv.Close()
	if _, err := Probe(context.Background(), nil, srv.URL); !errors.Is(err, ErrDead) {
		t.Fatal("502 от сервиса туннеля = туннель мёртв:", err)
	}
	code = 530
	if _, err := Probe(context.Background(), nil, srv.URL); !errors.Is(err, ErrDead) {
		t.Fatal(err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(502)
		w.Write([]byte("no tunnel"))
	}))
	defer srv2.Close()
	if _, err := Probe(context.Background(), nil, srv2.URL); !errors.Is(err, ErrDead) {
		t.Fatal("502 no tunnel = мёртвый", err)
	}
}

func TestShort(t *testing.T) {
	if Short(ErrNoName) == "" || !strings.Contains(Short(errors.New("x: HTTP 530")), "Cloudflare") || Short(nil) != "" {
		t.Fatal()
	}
}

func TestCloseAfterResponse(t *testing.T) {
	in := "GET /x HTTP/1.1\r\nHost: a\r\nConnection: keep-alive\r\n\r\n"
	got := string(closeAfterResponse([]byte(in)))
	if got != "GET /x HTTP/1.1\r\nConnection: close\r\nHost: a\r\nConnection: keep-alive\r\n\r\n" {
		t.Fatalf("%q", got)
	}
	ws := "GET /ws HTTP/1.1\r\nHost: a\r\nUpgrade: websocket\r\n\r\n"
	if string(closeAfterResponse([]byte(ws))) != ws {
		t.Fatal("Upgrade не трогаем")
	}
	if string(closeAfterResponse([]byte("\x16\x03\x01"))) != "\x16\x03\x01" {
		t.Fatal("не-HTTP не трогаем")
	}
}

func TestCloudPubURL(t *testing.T) {
	p, ok := Find("cloudpub")
	if !ok || !p.RF || p.Prepare == nil || Providers[0].ID != "cloudpub" {
		t.Fatal("cloudpub должен быть первым и российским")
	}
	line := "Сервис опубликован: [rtk] http://127.0.0.1:8080 -> https://wildly-suitable-fish.cloudpub.ru:443/"
	if u := FindURL(p, line); u != "https://wildly-suitable-fish.cloudpub.ru" {
		t.Fatalf("URL: %q", u)
	}
	if u := FindURL(p, "см. https://cloudpub.ru/docs"); u != "" {
		t.Fatalf("сайт сервиса принят за туннель: %q", u)
	}
	args := strings.Join(p.Args(8080), " ")
	if !strings.Contains(args, "publish -n rtk http 127.0.0.1:8080") || !strings.Contains(args, "-l warn") {
		t.Fatal(args)
	}
}
