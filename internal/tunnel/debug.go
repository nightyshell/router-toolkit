package tunnel

import (
	"context"
	"net"
	"regexp"
	"strconv"
	"time"
)

// DialHost — TCP-соединение к сервису туннеля через свой резолвер (с DoH-запасом).
func DialHost(ctx context.Context, addr string) (net.Conn, error) {
	host, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(ps)
	return dialHost(ctx, host, port)
}

// CloudflaredSSH — Quick Tunnel cloudflared к локальному SSH (ssh://): подключение снаружи через
// `cloudflared access ssh --hostname <адрес>` в ProxyCommand. Только если cloudflared уже установлен.
func CloudflaredSSH() Provider {
	return Provider{
		ID: "cloudflared-ssh", Binary: "cloudflared",
		Args: func(p int) []string {
			return []string{"tunnel", "--no-autoupdate", "--protocol", "http2", "--edge-ip-version", "4",
				"--metrics", freeAddr(), "--url", "ssh://127.0.0.1:" + strconv.Itoa(p)}
		},
		URLExpr:  regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`),
		Skip:     regexp.MustCompile(`^https://api\.trycloudflare\.com`),
		Ready:    regexp.MustCompile(`Registered tunnel connection`),
		Attempts: 2, AttemptWait: 25 * time.Second,
	}
}

// HaveBinary — программа есть в PATH.
func HaveBinary(name string) bool {
	_, err := lookPath(name)
	return err == nil
}
