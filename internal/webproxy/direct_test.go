package webproxy

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestListenPublicKeyed(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello")
	}))
	defer backend.Close()
	bu, _ := url.Parse(backend.URL)
	p, err := Start(bu.Host, "secret")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ln := freePort(t)
	stop, err := p.ListenPublic(ln)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	base := "http://127.0.0.1:" + strconv.Itoa(ln)
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("без ключа: %d, ожидался 401", resp.StatusCode)
	}
	nc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err = nc.Get(base + "/?k=secret")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 && resp.StatusCode != 200 {
		t.Fatalf("с ключом: %d", resp.StatusCode)
	}
	// без ключа публичный слушатель запрещён
	q, _ := Start(bu.Host, "")
	defer q.Close()
	if _, err := q.ListenPublic(ln + 1); err == nil {
		t.Fatal("ожидалась ошибка: без ключа публичный порт открывать нельзя")
	}
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
