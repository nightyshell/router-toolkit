//go:build !no_remote

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OWNER/router-toolkit/internal/apps"
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/tunnel"
	"github.com/OWNER/router-toolkit/internal/webproxy"
)

// cmdTunnelTest: rtk remote tunnel-test [провайдер|all]. Поднимает встроенную тестовую страницу на
// 127.0.0.1:<случайный порт>, публикует её через провайдера, проверяет снаружи и закрывает туннель.
func cmdTunnelTest(ctx context.Context, env *core.Env, a []string) error {
	ids := []string{"all"}
	if len(a) > 0 {
		ids = a
	}
	if len(ids) == 1 && ids[0] == "all" {
		ids = tunnel.IDs()
	}
	tok := make([]byte, 8)
	rand.Read(tok)
	token := "rtk-tunnel-test-" + hex.EncodeToString(tok)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, token+"\n")
	})}
	go srv.Serve(ln)
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	fmt.Fprintf(env.Out, "тестовая страница: 127.0.0.1:%d\n", port)
	okN := 0
	for _, id := range ids {
		p, ok := tunnel.Find(id)
		if !ok {
			fmt.Fprintf(env.Out, "✗ %s: неизвестный провайдер (есть: %s)\n", id, strings.Join(tunnel.IDs(), ", "))
			continue
		}
		t0 := time.Now()
		ss, err := tunnel.Start(ctx, p, port, 60*time.Second)
		if err != nil {
			fmt.Fprintln(env.Out, "✗", err)
			continue
		}
		fmt.Fprintf(env.Out, "  %s: адрес %s за %s\n", id, ss.URL, ss.Took.Round(100*time.Millisecond))
		body, code, err := fetchToken(ctx, ss.URL)
		ss.Stop()
		switch {
		case err != nil:
			fmt.Fprintf(env.Out, "✗ %s: снаружи не отвечает: %v\n", id, err)
			if p.Hint != "" {
				fmt.Fprintln(env.Out, "  ", p.Hint)
			}
		case strings.Contains(body, token):
			okN++
			fmt.Fprintf(env.Out, "✓ %s: работает, страница открылась через %s (HTTP %d)\n", id, time.Since(t0).Round(100*time.Millisecond), code)
		default:
			okN++
			fmt.Fprintf(env.Out, "✓ %s: туннель жив (HTTP %d), но сервис показал свою страницу (предупреждение/интерстишл)\n", id, code)
		}
	}
	if okN == 0 {
		return errors.New("ни один провайдер не заработал")
	}
	return nil
}

func fetchToken(ctx context.Context, url string) (string, int, error) {
	hc := tunnel.Client()
	var lastErr error
	for i := 0; i < 5; i++ {
		if i > 0 {
			time.Sleep(4 * time.Second)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		req.Header.Set("User-Agent", "curl/8 rtk-tunnel-test") // не браузер: часть сервисов не показывает интерстишл
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if resp.StatusCode == 530 || resp.StatusCode == 502 || resp.StatusCode == 404 && i < 4 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		return string(b), resp.StatusCode, nil
	}
	return "", 0, lastErr
}

// cmdWebTest: rtk remote web-test <приложение|порт> <провайдер> [секунд] — то же, что «Открыть доступ»
// (поиск рабочего адреса, прокси с ключом, туннель, проверка снаружи), но на заданный провайдер и с
// остановкой через N секунд (по умолчанию 90): время, чтобы открыть ссылку снаружи.
func cmdWebTest(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 2 {
		return errors.New("использование: web-test <приложение|порт> <провайдер> [секунд]")
	}
	port, err := strconv.Atoi(a[0])
	if err != nil {
		app, ok := apps.Get(a[0])
		if !ok {
			return fmt.Errorf("неизвестное приложение %q", a[0])
		}
		port = app.ActualPort()
	}
	p, ok := tunnel.Find(a[1])
	if !ok {
		return fmt.Errorf("неизвестный провайдер %q (есть: %s)", a[1], strings.Join(tunnel.IDs(), ", "))
	}
	secs := 90
	if len(a) > 2 {
		if n, err := strconv.Atoi(a[2]); err == nil && n > 0 {
			secs = n
		}
	}
	target, err := webproxy.FindTarget(ctx, port)
	if err != nil {
		return err
	}
	fmt.Fprintln(env.Out, "рабочий адрес приложения:", target)
	px, err := webproxy.Start(target, webproxy.RandomKey())
	if err != nil {
		return err
	}
	defer px.Close()
	ss, err := tunnel.Start(ctx, p, px.Port, 60*time.Second)
	if err != nil {
		return err
	}
	defer ss.Stop()
	fmt.Fprintf(env.Out, "адрес: %s (за %s)\n", ss.URL, ss.Took.Round(100*time.Millisecond))
	t0 := time.Now()
	verified, err := tunnel.WaitReachable(ctx, ss, 45*time.Second)
	fmt.Fprintf(env.Out, "проверка снаружи: verified=%v err=%v (за %s)\n", verified, err, time.Since(t0).Round(100*time.Millisecond))
	fmt.Fprintf(env.Out, "ССЫЛКА: %s\n", px.AccessURL(ss.URL))
	fmt.Fprintf(env.Out, "держу %d с\n", secs)
	select {
	case <-time.After(time.Duration(secs) * time.Second):
	case <-ctx.Done():
	}
	fmt.Fprintln(env.Out, "закрыто")
	return nil
}
