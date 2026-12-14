// Package netx: способы выхода в сеть, которые использует цепочка
// запасных вариантов: напрямую, через конкретный интерфейс (SO_BINDTODEVICE),
// через SOCKS5 или HTTP CONNECT прокси (sing-box/xray/firc/mihomo и т.п.).
package netx

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"
)

type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Route описывает один способ выхода: "direct", "iface:nwg0",
// "socks5://127.0.0.1:1080", "http://127.0.0.1:8080".
type Route string

func (r Route) Dialer() (DialFunc, error) {
	s := string(r)
	switch {
	case s == "" || s == "direct":
		d := &net.Dialer{Timeout: 10 * time.Second}
		return d.DialContext, nil
	case len(s) > 6 && s[:6] == "iface:":
		return IfaceDialer(s[6:]), nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "socks5", "socks5h":
		return Socks5Dialer(u.Host, u.User), nil
	case "http":
		return HTTPConnectDialer(u.Host), nil
	}
	return nil, fmt.Errorf("неизвестный маршрут %q", s)
}

// bindCtx: соединение закрывается, как только ctx завершён, а пока идёт рукопожатие — действует жёсткий срок
// (из ctx или def). Без этого прокси, принявший TCP и молчащий, подвешивал вызывающего навсегда.
// Возвращает функцию «рукопожатие закончено»: снимает срок и отвязывает ctx.
func bindCtx(ctx context.Context, c net.Conn, def time.Duration) (done func()) {
	dl, ok := ctx.Deadline()
	if !ok {
		dl = time.Now().Add(def)
	}
	c.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	return func() {
		stop()
		c.SetDeadline(time.Time{})
	}
}

// IfaceDialer привязывает сокет к Linux-интерфейсу (нужен root, Entware запускается от root).
func IfaceDialer(ifname string) DialFunc {
	d := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			err := c.Control(func(fd uintptr) {
				serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, ifname)
			})
			if err != nil {
				return err
			}
			return serr
		},
	}
	return d.DialContext
}

// Socks5Dialer — минимальный клиент SOCKS5 (RFC 1928/1929), без внешних зависимостей.
func Socks5Dialer(proxy string, user *url.Userinfo) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := &net.Dialer{Timeout: 10 * time.Second}
		c, err := d.DialContext(ctx, "tcp", proxy)
		if err != nil {
			return nil, err
		}
		done := bindCtx(ctx, c, 15*time.Second)
		fail := func(e error) (net.Conn, error) { done(); c.Close(); return nil, e }
		methods := []byte{5, 1, 0}
		if user != nil {
			methods = []byte{5, 2, 0, 2}
		}
		if _, err := c.Write(methods); err != nil {
			return fail(err)
		}
		var rep [2]byte
		if _, err := io.ReadFull(c, rep[:]); err != nil {
			return fail(err)
		}
		if rep[1] == 2 && user != nil {
			p, _ := user.Password()
			u := user.Username()
			b := append([]byte{1, byte(len(u))}, u...)
			b = append(append(b, byte(len(p))), p...)
			if _, err := c.Write(b); err != nil {
				return fail(err)
			}
			if _, err := io.ReadFull(c, rep[:]); err != nil || rep[1] != 0 {
				return fail(errors.New("socks5: auth failed"))
			}
		} else if rep[1] != 0 {
			return fail(errors.New("socks5: no acceptable auth"))
		}
		host, portS, err := net.SplitHostPort(addr)
		if err != nil {
			return fail(err)
		}
		port, _ := strconv.Atoi(portS)
		req := []byte{5, 1, 0, 3, byte(len(host))}
		req = append(req, host...)
		req = binary.BigEndian.AppendUint16(req, uint16(port))
		if _, err := c.Write(req); err != nil {
			return fail(err)
		}
		var hdr [4]byte
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			return fail(err)
		}
		if hdr[1] != 0 {
			return fail(fmt.Errorf("socks5: connect error %d", hdr[1]))
		}
		var skip int
		switch hdr[3] {
		case 1:
			skip = 4
		case 4:
			skip = 16
		case 3:
			var l [1]byte
			if _, err := io.ReadFull(c, l[:]); err != nil {
				return fail(err)
			}
			skip = int(l[0])
		}
		if _, err := io.CopyN(io.Discard, c, int64(skip+2)); err != nil {
			return fail(err)
		}
		done()
		if ctx.Err() != nil { // закрыто по ctx в момент завершения рукопожатия
			c.Close()
			return nil, ctx.Err()
		}
		return c, nil
	}
}

func HTTPConnectDialer(proxy string) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := &net.Dialer{Timeout: 10 * time.Second}
		c, err := d.DialContext(ctx, "tcp", proxy)
		if err != nil {
			return nil, err
		}
		done := bindCtx(ctx, c, 15*time.Second)
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, nil)
		done()
		if err != nil || resp.StatusCode != 200 {
			c.Close()
			if err == nil {
				err = fmt.Errorf("ответ прокси %s", resp.Status)
			}
			return nil, fmt.Errorf("http connect: %v", err)
		}
		if ctx.Err() != nil {
			c.Close()
			return nil, ctx.Err()
		}
		return c, nil
	}
}

// HTTPClient строит http.Client поверх выбранного маршрута.
func HTTPClient(r Route, timeout time.Duration) (*http.Client, error) {
	dial, err := r.Dialer()
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		DialContext:         dial,
		MaxIdleConns:        2,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   false, // экономия памяти
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}
