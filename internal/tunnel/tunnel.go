// Package tunnel: публикация локального порта в интернет без белого IP.
// Провайдеры (все бесплатные; ограничения — docs/ARCHITECTURE.md):
//   - localhost.run  — SSH reverse tunnel, клиент не нужен (dbclient из Entware), домен ротируется
//   - pinggy         — SSH reverse tunnel на порт 443, бесплатный туннель живёт 60 минут
//   - cloudflared    — Quick Tunnel *.trycloudflare.com, без аккаунта; бинарник ~25-29 МБ => только на USB
//   - ngrok (агент)  — 1 постоянный dev-домен на аккаунт; нужен токен и внешний агент (TODO)
//
// Для SSH и TCP-сервисов через HTTP-туннели используется ttyd/websocket или TCP-режим провайдера (TODO).
package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

type Provider struct {
	ID      string
	Binary  string // внешняя программа
	Args    func(localPort int) []string
	URLExpr *regexp.Regexp
	Limits  string
}

var Providers = []Provider{
	{
		ID: "localhost.run", Binary: "dbclient",
		Args: func(p int) []string {
			// -y принять ключ хоста (TOFU), -N без shell, -K keepalive.
			// TODO(проверить на роутере): поведение dbclient без ключа с localhost.run
			// (документация показывает OpenSSH: ssh -R 80:localhost:8080 localhost.run).
			return []string{"-y", "-N", "-K", "30", "-R", "80:127.0.0.1:" + strconv.Itoa(p), "nokey@localhost.run"}
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9.-]+\.lhr\.life|https://[a-z0-9.-]+\.localhost\.run`),
		Limits:  "домен меняется регулярно; общий канал",
	},
	{
		ID: "pinggy", Binary: "dbclient",
		Args: func(p int) []string {
			return []string{"-y", "-N", "-K", "30", "-p", "443", "-R", "0:127.0.0.1:" + strconv.Itoa(p), "free.pinggy.io"}
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9.-]+\.pinggy[-a-z.]*\.(link|io|online)`),
		Limits:  "бесплатный туннель 60 минут; сервер может спросить пароль (пустой) — dbclient без TTY, проверить",
	},
	{
		ID: "cloudflared", Binary: "cloudflared",
		Args: func(p int) []string {
			return []string{"tunnel", "--no-autoupdate", "--url", "http://127.0.0.1:" + strconv.Itoa(p)}
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`),
		Limits:  "временный домен, до 200 одновременных запросов, без SSE",
	},
}

func Find(id string) (Provider, bool) {
	for _, p := range Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Session — запущенный туннель.
type Session struct {
	Provider string
	Port     int
	URL      string
	cmd      *exec.Cmd
	Started  time.Time
}

func (s *Session) Stop() {
	if s.cmd != nil && s.cmd.Process != nil {
		s.cmd.Process.Kill()
		s.cmd.Wait()
	}
}

// Start запускает провайдера и ждёт публичный URL в его выводе.
func Start(ctx context.Context, p Provider, port int, wait time.Duration) (*Session, error) {
	if _, err := exec.LookPath(p.Binary); err != nil {
		return nil, fmt.Errorf("%s: не найден %s (opkg install ...)", p.ID, p.Binary)
	}
	cmd := exec.Command(p.Binary, p.Args(port)...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &Session{Provider: p.ID, Port: port, cmd: cmd, Started: time.Now()}
	found := make(chan string, 1)
	var once sync.Once
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if u := p.URLExpr.FindString(sc.Text()); u != "" {
				once.Do(func() { found <- u })
			}
		}
	}()
	go func() { cmd.Wait(); pw.Close() }()
	select {
	case u := <-found:
		s.URL = u
		return s, nil
	case <-time.After(wait):
		s.Stop()
		return nil, fmt.Errorf("%s: URL не получен за %v", p.ID, wait)
	case <-ctx.Done():
		s.Stop()
		return nil, ctx.Err()
	}
}
