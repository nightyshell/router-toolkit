//go:build !no_remote

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/OWNER/router-toolkit/internal/apps"
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/ipcheck"
	"github.com/OWNER/router-toolkit/internal/remote"
	"github.com/OWNER/router-toolkit/internal/tunnel"
)

type remoteMod struct{}

func init() { core.Register(remoteMod{}) }

func (remoteMod) Name() string { return "remote" }

var (
	tunMu    sync.Mutex
	sessions = map[string]*tunnel.Session{} // app -> session (живут в процессе демона)
)

func (remoteMod) Commands() []core.Command {
	return []core.Command{
		{Name: "apps", Label: "Веб-приложения", Help: "известные веб-приложения и что из них запущено", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdApps},
		{Name: "open", Label: "Открыть доступ", Help: "open <app> [часы] [источник-CIDR]: белый IP — порт на WAN, серый — туннель", TG: true, Menu: "🔓 Удалённый доступ", Admin: true, Run: cmdOpen},
		{Name: "close", Label: "Закрыть доступ", Help: "close <app>", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdClose},
		{Name: "status", Label: "Открытые доступы", Help: "открытые доступы", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdRemoteStatus},
		{Name: "tunnel-test", Help: "tunnel-test [провайдер|all]: поднять тестовый туннель к встроенной странице, проверить снаружи и закрыть", Run: cmdTunnelTest},
		{Name: "fw-apply", Help: "восстановить правила (вызывается ndm-хуком netfilter.d)", Run: cmdFWApply},
	}
}

// Start: фоновая очистка истёкших доступов и обновление DDNS.
func (remoteMod) Start(ctx context.Context, env *core.Env) error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	tick := 0
	for {
		select {
		case <-ctx.Done():
			stopTunnels()
			return nil
		case <-t.C:
		}
		s := remote.Load()
		n := len(s.Rules)
		s.Prune(time.Now())
		if len(s.Rules) != n {
			s.Save()
			if err := remote.FWApply(s, wanIf(ctx, env), log.Writer()); err != nil {
				log.Printf("remote fw: %v", err)
			}
		}
		tunMu.Lock()
		for app, ss := range sessions {
			if exp, ok := tunExpiry[app]; ok && time.Now().After(exp) {
				ss.Stop()
				delete(sessions, app)
				delete(tunFails, app)
				log.Printf("туннель %s закрыт по TTL", app)
			}
		}
		tunMu.Unlock()
		tick++
		if tick%3 == 0 { // раз в 3 минуты: жив ли туннель снаружи
			watchTunnels(ctx, env)
		}
	}
}

// watchTunnels перезапускает туннели, которые умерли (процесс завершился или два раза подряд
// не ответили снаружи). Адрес при этом меняется — новый виден в «Открытые доступы».
func watchTunnels(ctx context.Context, env *core.Env) {
	tunMu.Lock()
	snap := map[string]*tunnel.Session{}
	for app, ss := range sessions {
		snap[app] = ss
	}
	tunMu.Unlock()
	for app, ss := range snap {
		dead := !ss.Alive()
		if !dead {
			pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			_, err := tunnel.Probe(pctx, nil, ss.URL)
			cancel()
			tunMu.Lock()
			if err != nil {
				tunFails[app]++
				log.Printf("туннель %s (%s) не отвечает: %v", app, ss.URL, err)
			} else {
				tunFails[app] = 0
			}
			dead = tunFails[app] >= 2
			tunMu.Unlock()
		}
		if !dead {
			continue
		}
		ss.Stop()
		nss, p, err := startTunnel(ctx, env, ss.Port, log.Writer())
		tunMu.Lock()
		if cur := sessions[app]; cur != ss { // доступ закрыли/переоткрыли, пока перезапускали
			tunMu.Unlock()
			if nss != nil {
				nss.Stop()
			}
			continue
		}
		delete(tunFails, app)
		if err != nil {
			delete(sessions, app)
			log.Printf("туннель %s умер и не перезапустился: %v", app, err)
		} else {
			sessions[app] = nss
			log.Printf("туннель %s перезапущен: %s %s", app, p.ID, nss.URL)
		}
		tunMu.Unlock()
	}
}

// stopTunnels — при остановке демона гасим дочерние процессы туннелей.
func stopTunnels() {
	tunMu.Lock()
	defer tunMu.Unlock()
	for app, ss := range sessions {
		ss.Stop()
		delete(sessions, app)
	}
}

var (
	tunExpiry = map[string]time.Time{}
	tunFails  = map[string]int{} // подряд неудачных проверок снаружи
)

func wanIf(ctx context.Context, env *core.Env) string {
	return wanLinux(ctx, env)
}

func cmdApps(ctx context.Context, env *core.Env, _ []string) error {
	lp := apps.ListeningPorts()
	for _, a := range apps.Catalog {
		mark := "  "
		if lp[a.ActualPort()] {
			mark = "▶ "
		}
		fmt.Fprintln(env.Out, mark+a.String())
	}
	return nil
}

func cmdOpen(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 {
		return errors.New("укажите приложение (см. remote apps) или порт")
	}
	app, ok := apps.Get(a[0])
	if !ok {
		p, err := strconv.Atoi(a[0])
		if err != nil {
			return fmt.Errorf("неизвестное приложение %q", a[0])
		}
		app = apps.App{ID: "port" + a[0], Port: p, Proto: "http"}
	}
	hours := 2
	method := "" // "" = авто; "tunnel" = только туннель; "port" = порт на WAN (нужен белый IP)
	var rest []string
	for _, x := range a[1:] {
		switch x {
		case "--tunnel":
			method = "tunnel"
		case "--port":
			method = "port"
		default:
			rest = append(rest, x)
		}
	}
	if len(rest) > 0 {
		hours, _ = strconv.Atoi(rest[0])
	}
	ttl := time.Duration(max(hours, 1)) * time.Hour
	port := app.ActualPort()

	res, err := ipcheck.Check(ctx, ipAddrFromCfg(ctx, env), env.Cfg.List("ip.services", ipcheck.DefaultServices))
	if err != nil {
		return fmt.Errorf("не удалось определить тип IP: %w", err)
	}
	fmt.Fprintln(env.Out, res)
	if method == "port" && !res.White {
		return errors.New("порт на WAN доступен только при белом IP; сейчас IP серый — выберите туннель")
	}
	if method != "tunnel" && res.White && env.Cfg.Str("remote.mode", "auto") != "tunnel" {
		s := remote.Load()
		src := ""
		if len(rest) > 1 {
			src = rest[1]
		}
		s.Rules = append(s.Rules, remote.Rule{App: app.ID, Port: port, Source: src, Expires: time.Now().Add(ttl)})
		if err := s.Save(); err != nil {
			return err
		}
		if err := remote.FWApply(s, wanIf(ctx, env), env.Out); err != nil {
			return err
		}
		host := res.External.String()
		if d := env.Cfg.Str("ddns.duckdns_domain", ""); d != "" {
			host = d + ".duckdns.org"
			_ = remote.DuckDNSUpdate(ctx, http.DefaultClient, d, env.Cfg.Str("ddns.duckdns_token", ""), "")
		}
		fmt.Fprintf(env.Out, "Открыто до %s: %s:%d (%s)\n", time.Now().Add(ttl).Format("15:04"), host, port, app.Proto)
		if app.Proto == "http" {
			fmt.Fprintln(env.Out, "ВНИМАНИЕ: трафик без TLS. Включите авторизацию в приложении и ограничьте источник.")
		}
		return nil
	}
	if app.Proto != "http" {
		return errors.New("серый IP: SSH через HTTP-туннель пока не поддержан (план: TCP-режим pinggy/localhost.run или ttyd)")
	}
	ss, p, err := startTunnel(ctx, env, port, env.Out)
	if err != nil {
		return err
	}
	tunMu.Lock()
	if old := sessions[app.ID]; old != nil {
		old.Stop()
	}
	sessions[app.ID], tunExpiry[app.ID] = ss, time.Now().Add(ttl)
	delete(tunFails, app.ID)
	tunMu.Unlock()
	fmt.Fprintf(env.Out, "Туннель %s: %s → 127.0.0.1:%d (поднялся за %s; ограничения: %s)\n", p.ID, ss.URL, port, ss.Took.Round(time.Second), p.Limits)
	if p.Hint != "" {
		fmt.Fprintln(env.Out, p.Hint)
	}
	return nil
}

// tunnelOrder — порядок провайдеров (tunnel.providers), по умолчанию все известные.
func tunnelOrder(env *core.Env) []string {
	return env.Cfg.List("tunnel.providers", tunnel.IDs())
}

// startTunnel перебирает провайдеров, пока один не даст адрес, который отвечает снаружи.
// «Мёртвый» туннель (Cloudflare 530 — типично при блокировке ТСПУ) останавливается, пробуем следующий.
func startTunnel(ctx context.Context, env *core.Env, port int, out io.Writer) (*tunnel.Session, tunnel.Provider, error) {
	var errs []string
	for _, id := range tunnelOrder(env) {
		p, ok := tunnel.Find(id)
		if !ok {
			continue
		}
		ss, err := tunnel.Start(ctx, p, port, 60*time.Second)
		if err == nil {
			err = probeTunnel(ctx, ss)
			if err != nil {
				ss.Stop()
				if p.Hint != "" {
					err = fmt.Errorf("%w. %s", err, p.Hint)
				}
			}
		}
		if err != nil {
			errs = append(errs, err.Error())
			fmt.Fprintln(out, "✗", err)
			continue
		}
		return ss, p, nil
	}
	if len(errs) == 0 {
		return nil, tunnel.Provider{}, errors.New("нет ни одного провайдера туннелей (tunnel.providers)")
	}
	return nil, tunnel.Provider{}, errors.New("ни один туннель не поднялся")
}

// probeTunnel: несколько попыток — DNS нового имени и маршрут у сервиса появляются не мгновенно.
func probeTunnel(ctx context.Context, ss *tunnel.Session) error {
	var err error
	for i := 0; i < 4; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
		}
		pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err = tunnel.Probe(pctx, nil, ss.URL)
		cancel()
		if err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s: %s — %w", ss.Provider, ss.URL, err)
}

func ipAddrFromCfg(ctx context.Context, env *core.Env) netip.Addr {
	if a := env.Cfg.Str("ip.wan_addr", ""); a != "" {
		addr, _ := netip.ParseAddr(a)
		return addr
	}
	s, _ := detectWANAddr(ctx, env)
	a, _ := netip.ParseAddr(s)
	return a
}

func cmdClose(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 {
		return errors.New("укажите приложение")
	}
	s := remote.Load()
	k := s.Rules[:0]
	for _, r := range s.Rules {
		if r.App != a[0] {
			k = append(k, r)
		}
	}
	s.Rules = k
	s.Save()
	remote.FWApply(s, wanIf(ctx, env), env.Out)
	tunMu.Lock()
	if ss := sessions[a[0]]; ss != nil {
		ss.Stop()
		delete(sessions, a[0])
	}
	tunMu.Unlock()
	fmt.Fprintln(env.Out, "закрыто:", a[0])
	return nil
}

func cmdRemoteStatus(ctx context.Context, env *core.Env, _ []string) error {
	for _, r := range remote.Load().Rules {
		fmt.Fprintf(env.Out, "WAN %s :%d до %s %s\n", r.App, r.Port, r.Expires.Format("02.01 15:04"), r.Source)
	}
	tunMu.Lock()
	defer tunMu.Unlock()
	for app, ss := range sessions {
		fmt.Fprintf(env.Out, "туннель %s %s %s до %s\n", app, ss.Provider, ss.URL, tunExpiry[app].Format("15:04"))
	}
	return nil
}

func cmdFWApply(ctx context.Context, env *core.Env, _ []string) error {
	s := remote.Load()
	s.Prune(time.Now())
	return remote.FWApply(s, wanIf(ctx, env), env.Out)
}
