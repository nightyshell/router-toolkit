package tunnel

import (
	"context"
	"net"
	"os"
	"path/filepath"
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
			return []string{"tunnel", "--config", cfConfig(), "--no-autoupdate", "--protocol", "http2", "--edge-ip-version", "4",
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

// cfConfig — свой минимальный конфиг для Quick Tunnel. Иначе cloudflared читает системный
// /opt/etc/cloudflared/config.yml: если там всё закомментировано, он пишет «Configuration file … was empty» и
// завершается без адреса, а если там настроен именованный туннель — поднимает его вместо quick tunnel.
func cfConfig() string {
	p := filepath.Join(os.TempDir(), "rtk-cloudflared-quick.yml")
	if b, err := os.ReadFile(p); err != nil || len(b) == 0 {
		os.WriteFile(p, []byte("# rtk: quick tunnel, без системного config.yml\nno-autoupdate: true\n"), 0o600)
	}
	return p
}
