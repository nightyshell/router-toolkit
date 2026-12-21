package webproxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// z2kLike повторяет проверки auth.sh веб-панели z2k и lighttpd: Host — только адрес бэкенда,
// POST без Content-Length → 411, нужен X-Z2K-Panel / Sec-Fetch-Site: same-origin / Origin == http://Host.
func z2kLike(t *testing.T) *httptest.Server {
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.ContentLength < 0 {
			http.Error(w, "length required", http.StatusLengthRequired)
			return
		}
		if r.Host != strings.TrimPrefix(s.URL, "http://") {
			http.Error(w, "bad host "+r.Host, http.StatusForbidden)
			return
		}
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs == "cross-site" || sfs == "same-site" {
			http.Error(w, "cross", http.StatusForbidden)
			return
		}
		ok := r.Header.Get("X-Z2K-Panel") != "" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
		if o := r.Header.Get("Origin"); !ok && o != "" {
			ok = o == "http://"+r.Host
		}
		if !ok {
			http.Error(w, "no proof", http.StatusForbidden)
			return
		}
		b, _ := io.ReadAll(r.Body)
		io.WriteString(w, `{"ok":true,"body":"`+string(b)+`"}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func z2kDo(t *testing.T, base, method string, chunked bool, hdr map[string]string) (int, string) {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("action=restart")
		if chunked {
			body = io.MultiReader(body) // неизвестная длина → chunked, как от туннеля
		}
	}
	req, _ := http.NewRequest(method, base+"/cgi-bin/api/service", body)
	req.Host = "pub.tunnel.example"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestProxyZ2KPanel(t *testing.T) {
	o := z2kLike(t)
	p, err := Start(strings.TrimPrefix(o.URL, "http://"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	base := "http://127.0.0.1:" + strconv.Itoa(p.Port)
	cases := []struct {
		name, method string
		chunked      bool
		hdr          map[string]string
		want         int
	}{
		{"GET со страницы панели", "GET", false, map[string]string{"X-Z2K-Panel": "1", "Sec-Fetch-Site": "same-origin"}, 200},
		{"POST кнопки (X-Z2K-Panel)", "POST", false, map[string]string{"X-Z2K-Panel": "1"}, 200},
		{"POST chunked от туннеля", "POST", true, map[string]string{"X-Z2K-Panel": "1"}, 200},
		{"POST только с публичным Origin", "POST", true, map[string]string{"Origin": "https://pub.tunnel.example"}, 200},
		{"чужой Origin не переписывается", "POST", false, map[string]string{"Origin": "https://evil.example"}, 403},
		{"cross-site отклоняется", "POST", false, map[string]string{"X-Z2K-Panel": "1", "Sec-Fetch-Site": "cross-site"}, 403},
	}
	for _, c := range cases {
		code, body := z2kDo(t, base, c.method, c.chunked, c.hdr)
		if code != c.want {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
		if c.want == 200 && c.method == "POST" && !strings.Contains(body, "action=restart") {
			t.Errorf("%s: тело потеряно: %s", c.name, body)
		}
	}
}

func TestFindTargetPrefer(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer s.Close()
	port, _ := strconv.Atoi(s.URL[strings.LastIndex(s.URL, ":")+1:])
	for _, pref := range []string{"127.0.0.1", "0.0.0.0", "", "мусор"} {
		got, err := FindTargetPrefer(context.Background(), port, pref)
		if err != nil || got != "127.0.0.1:"+strconv.Itoa(port) {
			t.Fatal(pref, got, err)
		}
	}
}
