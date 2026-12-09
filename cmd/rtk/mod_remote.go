//go:build !no_remote

package main

import (
	"context"
	"errors"
	"fmt"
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
		{Name: "fw-apply", Help: "восстановить правила (вызывается ndm-хуком netfilter.d)", Run: cmdFWApply},
	}
}

// Start: фоновая очистка истёкших доступов и обновление DDNS.
func (remoteMod) Start(ctx context.Context, env *core.Env) error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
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
				log.Printf("туннель %s закрыт по TTL", app)
			}
		}
		tunMu.Unlock()
	}
}

var tunExpiry = map[string]time.Time{}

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
	order := env.Cfg.List("tunnel.providers", []string{"cloudflared", "localhost.run", "pinggy"})
	var lastErr error
	for _, id := range order {
		p, ok := tunnel.Find(id)
		if !ok {
			continue
		}
		ss, err := tunnel.Start(ctx, p, port, 40*time.Second)
		if err != nil {
			lastErr = err
			fmt.Fprintln(env.Out, "✗", err)
			continue
		}
		tunMu.Lock()
		if old := sessions[app.ID]; old != nil {
			old.Stop()
		}
		sessions[app.ID], tunExpiry[app.ID] = ss, time.Now().Add(ttl)
		tunMu.Unlock()
		fmt.Fprintf(env.Out, "Туннель %s: %s → 127.0.0.1:%d (ограничения: %s)\n", id, ss.URL, port, p.Limits)
		return nil
	}
	return fmt.Errorf("ни один туннель не поднялся: %v", lastErr)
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
