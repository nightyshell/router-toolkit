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
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/apps"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/remote"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
	"github.com/nightyshell/router-toolkit/internal/webproxy"
)

// cmdTunnelTest: rtk remote tunnel-test [провайдер|all]. Поднимает встроенную тестовую страницу на
// 127.0.0.1:<случайный порт>, публикует её через провайдера, проверяет снаружи и закрывает туннель.
func cmdTunnelTest(ctx context.Context, env *core.Env, a []string) error {
	bindCloudPub(env)
	ids := []string{"all"}
	if len(a) > 0 {
		ids = a
	}
	if len(ids) == 1 && ids[0] == "all" {
		ids = tunnelOrder(env)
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
	bindCloudPub(env)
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

// cmdAccessTest: rtk remote access-test <приложение|порт> [секунд] — ровно то, что делает кнопка «Открыть доступ»:
// прокси с ключом + туннели всех провайдеров параллельно. Печатает ходы запуска и итоговое сообщение,
// замеряет память процессов (rtk и каждого клиента туннеля), держит доступ N секунд (по умолчанию 90) и закрывает его.
func cmdAccessTest(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 1 {
		return errors.New("использование: access-test <приложение|порт> [секунд]")
	}
	port, err := strconv.Atoi(a[0])
	id := "port" + a[0]
	if err != nil {
		app, ok := apps.Get(a[0])
		if !ok {
			return fmt.Errorf("неизвестное приложение %q", a[0])
		}
		port, id = app.ActualPort(), app.ID
	}
	secs, kill := 90, ""
	for _, x := range a[1:] {
		if v, ok := strings.CutPrefix(x, "--kill="); ok {
			kill = v // проверка сторожка: убить клиента этого провайдера и прогнать один круг watchTunnels
		} else if n, err := strconv.Atoi(x); err == nil && n > 0 {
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
	t0 := time.Now()
	acc := openTunnels(env, id, remote.AppTitle(id), px.Port, px, time.Now().Add(time.Duration(secs)*time.Second))
	defer func() { tunMu.Lock(); dropApp(id); tunMu.Unlock() }()
	e2 := *env
	e2.Progress = func(t string) { fmt.Fprintf(env.Out, "--- %s\n%s\n", time.Since(t0).Round(time.Second), t) }
	text := waitOpen(ctx, &e2, acc, true)
	fmt.Fprintf(env.Out, "=== итог (%s)\n%s\n", time.Since(t0).Round(time.Second), text)
	tunMu.Lock()
	fmt.Fprintln(env.Out, "=== ссылки одной строкой:")
	for _, l := range acc.Links {
		if l.State == linkUp {
			fmt.Fprintf(env.Out, "LINK %s %s\n", l.P.ID, acc.url(l))
		}
	}
	tunMu.Unlock()
	if kill != "" {
		tunMu.Lock()
		for _, l := range acc.Links {
			if l.P.ID == kill && l.S != nil {
				fmt.Fprintf(env.Out, "=== убиваю клиента %s (pid %d), остальные не трогаю\n", kill, l.S.PID())
				l.S.Stop()
			}
		}
		tunMu.Unlock()
		t1 := time.Now()
		watchTunnels(ctx)
		time.Sleep(3 * time.Second)
		tunMu.Lock()
		fmt.Fprintf(env.Out, "=== после круга сторожка (%s):\n", time.Since(t1).Round(time.Second))
		for _, ln := range acc.summary() {
			fmt.Fprintln(env.Out, "  "+ln)
		}
		tunMu.Unlock()
	}
	hold := time.After(time.Duration(secs) * time.Second)
	mem := time.After(20 * time.Second)
	for {
		select {
		case <-mem:
			printRSS(env.Out, acc)
			mem = time.After(24 * time.Hour)
		case <-hold:
			printRSS(env.Out, acc)
			fmt.Fprintln(env.Out, "закрыто")
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

func printRSS(w io.Writer, a *access) {
	tunMu.Lock()
	defer tunMu.Unlock()
	total := rssKB(os.Getpid())
	fmt.Fprintf(w, "RSS rtk (процесс теста): %d КБ\n", total)
	for _, l := range a.Links {
		if l.S == nil {
			continue
		}
		n := rssKB(l.S.PID())
		total += n
		fmt.Fprintf(w, "RSS %-14s pid %d: %d КБ\n", l.P.ID, l.S.PID(), n)
	}
	fmt.Fprintf(w, "RSS всего (rtk + клиенты): %d КБ\n", total)
}
