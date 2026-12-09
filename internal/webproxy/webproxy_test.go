package webproxy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func origin(t *testing.T) (*httptest.Server, *http.Header) {
	var seen http.Header
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		seen.Set("X-Test-Host", r.Host)
		switch r.URL.Path {
		case "/redir":
			http.Redirect(w, r, "http://192.168.10.1/login", http.StatusFound)
		case "/cookie":
			w.Header().Add("Set-Cookie", "a=b; Domain=192.168.10.1; Path=/; HttpOnly")
			w.Header().Add("Set-Cookie", "c=d; Path=/")
		default:
			io.WriteString(w, "login page")
		}
	}))
	t.Cleanup(s.Close)
	return s, &seen
}

func get(t *testing.T, c *http.Client, u string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestProxyForwardsAndStrips(t *testing.T) {
	o, seen := origin(t)
	p, err := Start(strings.TrimPrefix(o.URL, "http://"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	base := "http://127.0.0.1:" + strconv.Itoa(p.Port)
	_, body := get(t, http.DefaultClient, base+"/", map[string]string{
		"X-Forwarded-For": "1.2.3.4", "X-Real-IP": "1.2.3.4", "Forwarded": "for=1.2.3.4", "CF-Connecting-IP": "1.2.3.4",
		"CF-Ray": "x", "X-Forwarded-Proto": "https", "Referer": base + "/a", "Cookie": "keep=1; rtk_gate=zzz",
	})
	if body != "login page" {
		t.Fatal(body)
	}
	h := *seen
	for _, k := range []string{"X-Forwarded-For", "X-Real-Ip", "Forwarded", "Cf-Connecting-Ip", "Cf-Ray", "X-Forwarded-Proto"} {
		if h.Get(k) != "" {
			t.Errorf("заголовок %s дошёл до приложения: %q", k, h.Get(k))
		}
	}
	if h.Get("X-Test-Host") != strings.TrimPrefix(o.URL, "http://") {
		t.Errorf("Host = %q", h.Get("X-Test-Host"))
	}
	if !strings.HasPrefix(h.Get("Referer"), o.URL) {
		t.Errorf("Referer = %q", h.Get("Referer"))
	}
	if c := h.Get("Cookie"); c != "keep=1" {
		t.Errorf("Cookie = %q", c)
	}
}

func TestProxyRewritesLocationAndCookie(t *testing.T) {
	o, _ := origin(t)
	p, _ := Start(strings.TrimPrefix(o.URL, "http://"), "")
	defer p.Close()
	base := "http://127.0.0.1:" + strconv.Itoa(p.Port)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ := get(t, c, base+"/redir", nil)
	if l := resp.Header.Get("Location"); l != "/login" {
		t.Errorf("Location = %q", l)
	}
	resp, _ = get(t, c, base+"/cookie", nil)
	cs := resp.Header.Values("Set-Cookie")
	if len(cs) != 2 || strings.Contains(strings.ToLower(cs[0]), "domain") {
		t.Errorf("cookies %q", cs)
	}
}

func TestGate(t *testing.T) {
	o, _ := origin(t)
	p, _ := Start(strings.TrimPrefix(o.URL, "http://"), "secretkey")
	defer p.Close()
	base := "http://127.0.0.1:" + strconv.Itoa(p.Port)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if resp, body := get(t, c, base+"/", nil); resp.StatusCode != 401 || strings.Contains(body, "login page") {
		t.Fatal("без ключа должен быть 401", resp.StatusCode, body)
	}
	if resp, _ := get(t, c, base+"/?k=wrong", nil); resp.StatusCode != 401 {
		t.Fatal("неверный ключ", resp.StatusCode)
	}
	resp, _ := get(t, c, base+"/app?x=1&k=secretkey", nil)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/app?x=1" {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	ck := resp.Header.Get("Set-Cookie")
	if !strings.Contains(ck, "rtk_gate=secretkey") || !strings.Contains(ck, "HttpOnly") {
		t.Fatal(ck)
	}
	_, body := get(t, c, base+"/", map[string]string{"Cookie": "rtk_gate=secretkey"})
	if body != "login page" {
		t.Fatal(body)
	}
	if p.AccessURL("https://x.example/") != "https://x.example/?k=secretkey" {
		t.Fatal(p.AccessURL("https://x.example/"))
	}
}

func TestWebSocketUpgrade(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 2048)
				n, _ := c.Read(buf)
				if !strings.Contains(strings.ToLower(string(buf[:n])), "upgrade: websocket") {
					return
				}
				c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
				m, _ := c.Read(buf)
				c.Write(buf[:m]) // эхо
			}()
		}
	}()
	p, _ := Start(ln.Addr().String(), "")
	defer p.Close()
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(p.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("GET /ws HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"))
	buf := make([]byte, 1024)
	n, _ := c.Read(buf)
	if !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 101") {
		t.Fatal(string(buf[:n]))
	}
	c.Write([]byte("ping"))
	n, _ = c.Read(buf)
	if string(buf[:n]) != "ping" {
		t.Fatal(string(buf[:n]))
	}
}

func TestFindTarget(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	defer s.Close()
	port, _ := strconv.Atoi(s.URL[strings.LastIndex(s.URL, ":")+1:])
	got, err := FindTarget(context.Background(), port)
	if err != nil || got != "127.0.0.1:"+strconv.Itoa(port) {
		t.Fatal(got, err)
	}
	if _, err := FindTarget(context.Background(), 1); err == nil {
		t.Fatal("ожидалась ошибка")
	}
}

func TestRewriteLocation(t *testing.T) {
	for in, want := range map[string]string{
		"http://192.168.10.1/a?b=1":  "/a?b=1",
		"http://192.168.10.1:80":     "/",
		"https://example.com/x":      "https://example.com/x",
		"/rel":                       "/rel",
		"http://my.keenetic.local/z": "/z",
	} {
		if g := RewriteLocation(in, "192.168.10.1:80"); g != want {
			t.Errorf("%s → %s, want %s", in, g, want)
		}
	}
}
