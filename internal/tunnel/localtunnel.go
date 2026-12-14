package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	ltAPI      = "https://localtunnel.me/?new"
	ltPassword = "https://loca.lt/mytunnelpassword"
)

// startLocaltunnel — клиент протокола localtunnel: GET /?new → {id, port, url, max_conn_count}; затем
// max_conn_count TCP-соединений на host:port, каждое после первого байта соединяется с локальным портом.
func startLocaltunnel(ctx context.Context, port int) (*NativeConn, error) {
	hc := Client()
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(rctx, http.MethodGet, ltAPI, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("localtunnel.me не отвечает: %w", err)
	}
	var info struct {
		ID      string `json:"id"`
		Port    int    `json:"port"`
		MaxConn int    `json:"max_conn_count"`
		URL     string `json:"url"`
		Message string `json:"message"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()
	if err := json.Unmarshal(body, &info); err != nil || info.Port == 0 || info.URL == "" {
		return nil, fmt.Errorf("localtunnel.me: непонятный ответ (HTTP %d) %s", resp.StatusCode, strings.TrimSpace(string(body[:min(len(body), 120)])))
	}
	if info.MaxConn < 1 {
		info.MaxConn = 2
	}
	if info.MaxConn > 4 {
		info.MaxConn = 4 // нам хватает: страница веб-интерфейса грузится по 2–4 соединениям
	}
	u, _ := url.Parse(ltAPI)
	host := u.Hostname()

	// пароль туннеля — внешний адрес роутера, каким его видит loca.lt
	extra := ""
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	if preq, err := http.NewRequestWithContext(pctx, http.MethodGet, ltPassword, nil); err == nil {
		if presp, err := hc.Do(preq); err == nil {
			b, _ := io.ReadAll(io.LimitReader(presp.Body, 128))
			presp.Body.Close()
			if ip := strings.TrimSpace(string(b)); net.ParseIP(ip) != nil {
				extra = "Пароль туннеля (если сайт попросит): " + ip
			}
		}
	}
	pcancel()

	done := make(chan struct{})
	wctx, wcancel := context.WithCancel(ctx)
	var h health
	h.ok()
	var wg sync.WaitGroup
	for i := 0; i < info.MaxConn; i++ {
		wg.Add(1)
		go func() {
			defer safe.Recover("tunnel/localtunnel")
			defer wg.Done()
			for wctx.Err() == nil {
				if ltWorker(wctx, host, info.Port, port, &h) {
					continue // соединение отработало — сразу открываем следующее
				}
				select {
				case <-wctx.Done():
				case <-time.After(2 * time.Second):
				}
			}
		}()
	}
	var once sync.Once
	stop := func() { once.Do(func() { wcancel(); close(done) }) }
	go func() {
		defer safe.Recover("tunnel/localtunnel")
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
				if !h.fresh(60 * time.Second) {
					stop()
					return
				}
			}
		}
	}()
	go func() { defer safe.Recover("tunnel/localtunnel"); <-wctx.Done(); stop() }()
	return &NativeConn{URL: info.URL, Extra: extra, Done: done, Stop: func() { stop(); wg.Wait() }}, nil
}

// ltWorker держит одно соединение с сервисом: ждёт первый байт запроса, открывает локальное, гонит данные.
// true — соединение действительно обслужило запрос (можно сразу открывать новое).
func ltWorker(ctx context.Context, host string, rport, lport int, h *health) bool {
	rc, err := dialHost(ctx, host, rport)
	if err != nil {
		return false
	}
	h.ok()
	go func() { defer safe.Recover("tunnel/localtunnel"); <-ctx.Done(); rc.Close() }()
	buf := make([]byte, 32*1024)
	n, err := rc.Read(buf)
	if n == 0 || (err != nil && n == 0) {
		rc.Close()
		return false
	}
	lc, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", lport), 5*time.Second)
	if err != nil {
		rc.Close()
		return false
	}
	// У localtunnel.me всего 2 соединения на туннель, а браузер держит keep-alive: без этого оба быстро
	// оказываются заняты простаивающими соединениями и новые запросы получают 502. Просим закрывать соединение
	// после ответа — тогда соединение с сервисом освобождается сразу.
	if _, err := lc.Write(closeAfterResponse(buf[:n])); err != nil {
		rc.Close()
		lc.Close()
		return false
	}
	h.ok()
	pipe(rc, lc)
	return true
}

// closeAfterResponse вставляет «Connection: close» в первый HTTP-запрос (не трогает Upgrade/WebSocket и не-HTTP).
func closeAfterResponse(b []byte) []byte {
	i := bytes.Index(b, []byte("\r\n"))
	if i <= 0 || !bytes.Contains(b[:i], []byte(" HTTP/1.")) {
		return b
	}
	end := bytes.Index(b, []byte("\r\n\r\n"))
	if end < 0 {
		end = len(b)
	}
	if bytes.Contains(bytes.ToLower(b[:end]), []byte("\r\nupgrade:")) {
		return b
	}
	out := make([]byte, 0, len(b)+19)
	out = append(out, b[:i+2]...)
	out = append(out, "Connection: close\r\n"...)
	return append(out, b[i+2:]...)
}
