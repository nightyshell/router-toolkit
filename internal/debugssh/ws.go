package debugssh

// SSH поверх HTTPS: встроенный SSH-сервер доступен через WebSocket по секретному пути (/ws/<токен>),
// а сам HTTP-порт публикуют обычные HTTP-туннели (CloudPub, loca.lt, pinggy, localhost.run, cloudflared).
// Нужно помощникам, у которых наружу открыт только HTTPS (часто — через прокси).
// Свой минимальный WebSocket (RFC 6455, бинарные кадры) — без новых зависимостей.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// WSMarker — тело ответа на обычный GET по секретному пути (проверка живости адреса снаружи).
const WSMarker = "rtk-debug-ok"

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// NewToken — случайный секрет для пути (новый на каждую сессию).
func NewToken() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// WSHandler — HTTP-обработчик: /ws/<token> с Upgrade: websocket → SSH; GET без Upgrade → WSMarker; всё прочее → 404.
func WSHandler(srv *Server, token string) http.Handler {
	want := []byte("/ws/" + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(strings.TrimSuffix(r.URL.Path, "/")), want) != 1 {
			http.NotFound(w, r)
			return
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			fmt.Fprintln(w, WSMarker+": SSH поверх WebSocket; подключение: ssh -o ProxyCommand=\"rtk debug connect <этот адрес>\" root@rtk")
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		hj, ok := w.(http.Hijacker)
		if key == "" || !ok {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		c, brw, err := hj.Hijack()
		if err != nil {
			return
		}
		fmt.Fprintf(brw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wsAccept(key))
		if err := brw.Flush(); err != nil {
			c.Close()
			return
		}
		src := "через " + RouteOfHost(r.Host) + " (HTTPS), адрес выхода " + clientIP(r)
		srv.ServeConn(newWSConn(c, brw.Reader, false), src)
	})
}

// RouteOfHost — какой туннель привёл запрос (по имени хоста).
func RouteOfHost(host string) string {
	h := strings.ToLower(host)
	if i := strings.LastIndex(h, ":"); i > 0 {
		h = h[:i]
	}
	for _, x := range [][2]string{{"cloudpub.ru", "CloudPub"}, {"loca.lt", "loca.lt"}, {"pinggy", "pinggy"},
		{"lhr.life", "localhost.run"}, {"localhost.run", "localhost.run"}, {"trycloudflare.com", "cloudflared"}} {
		if strings.Contains(h, x[0]) {
			return x[1]
		}
	}
	if h == "" {
		return "туннель"
	}
	return h
}

func clientIP(r *http.Request) string {
	for _, h := range []string{"Cf-Connecting-Ip", "X-Real-Ip", "X-Forwarded-For"} {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(h), ",")[0]); v != "" {
			return v
		}
	}
	return r.RemoteAddr
}

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// ServeHTTP — HTTP-сервер на 127.0.0.1:0 для туннелей. Возвращает порт и функцию остановки.
func ServeHTTP(h http.Handler) (int, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, nil, err
	}
	hs := &http.Server{Handler: h, ReadHeaderTimeout: 20 * time.Second}
	go hs.Serve(ln)
	return ln.Addr().(*net.TCPAddr).Port, func() { hs.Close() }, nil
}

// ---------- кадры ----------

type wsConn struct {
	net.Conn
	r      *bufio.Reader
	client bool // клиент маскирует кадры
	wmu    sync.Mutex
	rmu    sync.Mutex
	left   int64 // остаток полезной нагрузки текущего кадра данных
	mask   [4]byte
	masked bool
	pos    int64
	closed bool
}

func newWSConn(c net.Conn, r *bufio.Reader, client bool) *wsConn {
	if r == nil {
		r = bufio.NewReader(c)
	}
	return &wsConn{Conn: c, r: r, client: client}
}

func (c *wsConn) writeFrame(op byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|op)
	mbit := byte(0)
	if c.client {
		mbit = 0x80
	}
	switch n := len(p); {
	case n < 126:
		hdr = append(hdr, mbit|byte(n))
	case n < 65536:
		hdr = append(hdr, mbit|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, mbit|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	if c.client {
		var m [4]byte
		rand.Read(m[:])
		hdr = append(hdr, m[:]...)
		q := make([]byte, len(p))
		for i := range p {
			q[i] = p[i] ^ m[i%4]
		}
		p = q
	}
	if _, err := c.Conn.Write(append(hdr, p...)); err != nil {
		return err
	}
	return nil
}

func (c *wsConn) Write(p []byte) (int, error) {
	const max = 32 << 10
	n := 0
	for len(p) > 0 {
		k := min(len(p), max)
		if err := c.writeFrame(2, p[:k]); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

// nextHeader читает заголовок кадра; управляющие кадры обрабатывает сам.
func (c *wsConn) nextHeader() error {
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return err
		}
		op := h[0] & 0x0f
		n := int64(h[1] & 0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return err
			}
			n = int64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(c.r, b[:]); err != nil {
				return err
			}
			n = int64(binary.BigEndian.Uint64(b[:]))
		}
		masked := h[1]&0x80 != 0
		var m [4]byte
		if masked {
			if _, err := io.ReadFull(c.r, m[:]); err != nil {
				return err
			}
		}
		if op >= 8 { // close / ping / pong
			if n > 125 {
				return errors.New("websocket: слишком длинный управляющий кадр")
			}
			p := make([]byte, n)
			if _, err := io.ReadFull(c.r, p); err != nil {
				return err
			}
			if masked {
				for i := range p {
					p[i] ^= m[i%4]
				}
			}
			switch op {
			case 8:
				c.writeFrame(8, nil)
				return io.EOF
			case 9:
				c.writeFrame(10, p)
			}
			continue
		}
		c.left, c.mask, c.masked, c.pos = n, m, masked, 0
		if n == 0 {
			continue
		}
		return nil
	}
}

func (c *wsConn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if c.left == 0 {
		if err := c.nextHeader(); err != nil {
			return 0, err
		}
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	if c.masked {
		for i := 0; i < n; i++ {
			p[i] ^= c.mask[(c.pos+int64(i))%4]
		}
	}
	c.pos += int64(n)
	c.left -= int64(n)
	return n, err
}

func (c *wsConn) Close() error {
	c.wmu.Lock()
	closed := c.closed
	c.closed = true
	c.wmu.Unlock()
	if !closed {
		c.writeFrame(8, []byte{0x03, 0xe8})
	}
	return c.Conn.Close()
}

// ---------- клиент ----------

// WSDial — прямое TCP-соединение клиента WebSocket (на роутере подменяется резолвером с DoH-запасом).
var WSDial = func(ctx context.Context, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

// DialWS — WebSocket-соединение к адресу https://… (или http://, wss://, ws://). Учитывает HTTPS_PROXY/HTTP_PROXY/NO_PROXY.
func DialWS(ctx context.Context, raw string) (net.Conn, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	secure := false
	switch u.Scheme {
	case "https", "wss":
		secure = true
	case "http", "ws":
	default:
		return nil, fmt.Errorf("адрес должен начинаться с https://")
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = map[bool]string{true: "443", false: "80"}[secure]
	}
	addr := net.JoinHostPort(host, port)
	// прокси из окружения
	pu := proxyFor(secure, host)
	d := &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}
	var c net.Conn
	if pu != nil {
		pa := pu.Host
		if pu.Port() == "" {
			pa = net.JoinHostPort(pu.Hostname(), map[string]string{"https": "443"}[pu.Scheme])
			if pu.Scheme != "https" {
				pa = net.JoinHostPort(pu.Hostname(), "80")
			}
		}
		if c, err = d.DialContext(ctx, "tcp", pa); err != nil {
			return nil, fmt.Errorf("прокси %s: %w", pa, err)
		}
		if pu.Scheme == "https" {
			tc := tls.Client(c, &tls.Config{ServerName: pu.Hostname()})
			if err := tc.HandshakeContext(ctx); err != nil {
				c.Close()
				return nil, err
			}
			c = tc
		}
		req := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
		if pu.User != nil {
			pw, _ := pu.User.Password()
			req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(pu.User.Username()+":"+pw)) + "\r\n"
		}
		c.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.WriteString(c, req+"\r\n"); err != nil {
			c.Close()
			return nil, err
		}
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("прокси: %w", err)
		}
		if resp.StatusCode != 200 {
			c.Close()
			return nil, fmt.Errorf("прокси ответил %s", resp.Status)
		}
		c.SetDeadline(time.Time{})
	} else if c, err = WSDial(ctx, addr); err != nil {
		return nil, err
	}
	if secure {
		tc := tls.Client(c, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, err
		}
		c = tc
	}
	kb := make([]byte, 16)
	rand.Read(kb)
	key := base64.StdEncoding.EncodeToString(kb)
	path := u.RequestURI()
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nUser-Agent: rtk-debug-connect\r\n" +
		"Bypass-Tunnel-Reminder: 1\r\nX-Pinggy-No-Screen: 1\r\n\r\n" // loca.lt и pinggy: без страницы-предупреждения
	c.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("ответ сервера: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		c.Close()
		return nil, fmt.Errorf("сервер не принял WebSocket: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		c.Close()
		return nil, errors.New("неверный ответ WebSocket (Sec-WebSocket-Accept)")
	}
	c.SetDeadline(time.Time{})
	return newWSConn(c, br, true), nil
}

// Pipe — ProxyCommand: stdin → соединение, соединение → stdout; ping раз в 25 с держит прокси/туннели.
func Pipe(conn net.Conn, in io.Reader, out io.Writer) error {
	done := make(chan error, 2)
	go func() { defer safe.Recover("debugssh/ws"); _, err := io.Copy(conn, in); done <- err }()
	go func() { defer safe.Recover("debugssh/ws"); _, err := io.Copy(out, conn); done <- err }()
	if wc, ok := conn.(*wsConn); ok {
		go func() {
			defer safe.Recover("debugssh/ws")
			t := time.NewTicker(25 * time.Second)
			defer t.Stop()
			for range t.C {
				if wc.writeFrame(9, nil) != nil {
					return
				}
			}
		}()
	}
	err := <-done
	conn.Close()
	return err
}

// ProbeWS — честная проверка HTTPS-маршрута: настоящий WebSocket на секретный путь и баннер SSH встроенного сервера.
func ProbeWS(ctx context.Context, u string) error {
	c, err := DialWS(ctx, u)
	if err != nil {
		return err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	buf := make([]byte, 0, 64)
	tmp := make([]byte, 64)
	for len(buf) < 8 {
		n, err := c.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	if !strings.HasPrefix(string(buf), "SSH-2.0-") {
		return fmt.Errorf("по WebSocket нет баннера SSH")
	}
	return nil
}

// ProbeHTTPS — снаружи открыть адрес /ws/<токен> и проверить маркер (живость HTTPS-маршрута).
func ProbeHTTPS(ctx context.Context, hc *http.Client, u string) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	req.Header.Set("Bypass-Tunnel-Reminder", "1")
	req.Header.Set("X-Pinggy-No-Screen", "1")
	req.Header.Set("User-Agent", "rtk-debug-probe")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if !strings.Contains(string(b), WSMarker) {
		return fmt.Errorf("ответ %d без маркера", resp.StatusCode)
	}
	return nil
}

func getenv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
		if v := strings.TrimSpace(os.Getenv(strings.ToLower(n))); v != "" {
			return v
		}
	}
	return ""
}

// proxyFor — прокси из HTTPS_PROXY / HTTP_PROXY / ALL_PROXY с учётом NO_PROXY (каждый вызов читает окружение заново).
func proxyFor(secure bool, host string) *url.URL {
	var v string
	if secure {
		v = getenv("HTTPS_PROXY", "ALL_PROXY")
	} else {
		v = getenv("HTTP_PROXY", "ALL_PROXY")
	}
	if v == "" {
		return nil
	}
	for _, np := range strings.Split(getenv("NO_PROXY"), ",") {
		np = strings.TrimPrefix(strings.TrimSpace(np), "*")
		if np == "" {
			continue
		}
		if np == "*" || host == strings.TrimPrefix(np, ".") || strings.HasSuffix(host, "."+strings.TrimPrefix(np, ".")) {
			return nil
		}
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || strings.HasPrefix(u.Scheme, "socks") {
		return nil
	}
	return u
}
