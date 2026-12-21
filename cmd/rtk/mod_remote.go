//go:build !no_remote

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/safe"

	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/nightyshell/router-toolkit/internal/apps"
	"github.com/nightyshell/router-toolkit/internal/cloudpub"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/deps"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
	"github.com/nightyshell/router-toolkit/internal/remote"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
	"github.com/nightyshell/router-toolkit/internal/tz"
	"github.com/nightyshell/router-toolkit/internal/webproxy"
)

type remoteMod struct{}

func init() { core.Register(remoteMod{}) }

func (remoteMod) Name() string { return "remote" }

func (remoteMod) Commands() []core.Command {
	return []core.Command{
		{Name: "apps", Label: "Веб-приложения", Help: "известные веб-приложения и что из них запущено", TG: true, Menu: menu.Remote, Run: cmdApps},
		{Name: "open", Label: "Открыть доступ", Help: "open <app> [часы] [источник-CIDR]: белый IP — порт на WAN, серый — туннель", TG: true, Menu: menu.Remote, Admin: true, Run: cmdOpen},
		{Name: "close", Label: "Закрыть доступ", Help: "close <app>", TG: true, Menu: menu.Remote, Run: cmdClose},
		{Name: "status", Label: "Открытые доступы", Help: "открытые доступы", TG: true, Menu: menu.Remote, Run: cmdRemoteStatus},
		{Name: "tunnel-test", Help: "tunnel-test [провайдер|all]: поднять тестовый туннель к встроенной странице, проверить снаружи и закрыть", Run: cmdTunnelTest},
		{Name: "access-test", Help: "access-test <приложение|порт> [секунд]: открыть доступ как кнопка «Открыть доступ» (все туннели сразу), показать ссылки и память, закрыть", Run: cmdAccessTest},
		{Name: "web-test", Help: "web-test <приложение|порт> <провайдер> [секунд]: открыть веб-интерфейс через прокси и туннель на время проверки", Run: cmdWebTest},
		{Name: "cloudpub", Help: "cloudpub [status|connect|disconnect]: CloudPub (работает из России); connect читает токен или «email пароль» со стандартного ввода", Run: cmdCloudPub},
		{Name: "cloudflare", Label: "Резервный Cloudflare", Help: "cloudflare [status|on|off|remove]: резервный туннель Cloudflare (по умолчанию выключен; ~25 МБ места, ~35 МБ памяти)", TG: true, Menu: menu.Remote, Admin: true, Run: cmdCloudflare},
		{Name: "fw-apply", Help: "восстановить правила (вызывается ndm-хуком netfilter.d)", Run: cmdFWApply},
	}
}

// Start: фоновая очистка истёкших доступов и обновление DDNS.
func (remoteMod) Start(ctx context.Context, env *core.Env) error {
	bindCloudPub(env)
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
		var expired []*access
		for app, a := range accesses {
			if time.Now().After(a.Expiry) {
				expired = append(expired, a)
				dropApp(app)
				log.Printf("доступ %s закрыт по TTL", app)
			}
		}
		tunMu.Unlock()
		for _, a := range expired {
			notifyExpired(a)
		}
		tick++
		watchTunnels(ctx) // раз в минуту: жив ли каждый туннель снаружи
	}
}

func wanIf(ctx context.Context, env *core.Env) string {
	return wanLinux(ctx, env)
}

func cmdApps(ctx context.Context, env *core.Env, _ []string) error {
	lp := apps.ListeningPorts()
	for _, a := range apps.InstalledCatalog("/", lp) {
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
		fmt.Fprintf(env.Out, "Открыто до %s: %s:%d (%s)\n", tz.Label(time.Now().Add(ttl)), host, port, app.Proto)
		if app.Proto == "http" {
			fmt.Fprintln(env.Out, "ВНИМАНИЕ: трафик без TLS. Включите авторизацию в приложении и ограничьте источник.")
		}
		return nil
	}
	if app.Proto != "http" {
		return errors.New("серый IP: SSH через HTTP-туннель пока не поддержан (план: TCP-режим pinggy/localhost.run или ttyd)")
	}
	// Туннели смотрят не на приложение, а на небольшой прокси: веб-интерфейс Keenetic отвечает 403 на
	// 127.0.0.1 (нужен адрес домашней сети), а перед открытым в интернет интерфейсом нужен ключ доступа.
	target, err := webproxy.FindTargetPrefer(ctx, port, app.BindHost())
	if err != nil {
		return err
	}
	key := ""
	if env.Cfg.Bool("remote.gate", true) {
		key = webproxy.RandomKey()
	}
	px, err := webproxy.Start(target, key)
	if err != nil {
		return err
	}
	acc := openTunnels(env, app.ID, remote.AppTitle(app.ID), px.Port, px, time.Now().Add(ttl))
	acc.startDirect()
	tunMu.Lock()
	acc.target = target
	acc.screen = env.Screen
	if env.Screen != nil {
		if rs, ok := env.Screen.(interface{ Bind(string) }); ok {
			rs.Bind(accessRoute(app.ID)) // дальше экран доступа правит окно, только пока он там открыт
		}
		acc.chat, acc.msg = env.Screen.Ref()
	}
	saveAccesses()
	tunMu.Unlock()
	safe.Go("mod_remote", func() { acc.followUpdates() })
	text := waitOpen(ctx, env, acc, key != "")
	if env.Screen != nil {
		if env.Flags != nil {
			env.Flags.OwnScreen = true
		}
		acc.publish()
		return nil
	}
	tunMu.Lock()
	up := upCount(viewOf(acc))
	tunMu.Unlock()
	note, _ := cfOffer(env, up)
	if note != "" {
		note += " Команда: cloudflare on"
	}
	fmt.Fprintln(env.Out, text+note)
	return nil
}

// ensureTunnelDeps ставит клиента провайдера, если его нет: OpenSSH для ssh-провайдеров (dbclient с этими
// сервисами не работает), cloudflared для Cloudflare. Тяжёлый cloudflared (~25 МБ) ставится только если
// хватает места — иначе Ensure честно скажет, сколько нужно.
func ensureTunnelDeps(ctx context.Context, p tunnel.Provider, out io.Writer) error {
	var need deps.Need
	switch {
	case p.SSH:
		need = deps.Need{Name: "ssh (OpenSSH)", Pkg: "openssh-client", OK: tunnel.HaveOpenSSH}
	default:
		n, ok := deps.Bin(p.Binary)
		if !ok {
			return nil
		}
		need = n
	}
	return deps.Ensure(ctx, out, need)
}

// tunnelOrder — порядок провайдеров (tunnel.providers), по умолчанию все известные.
// CloudPub участвует, только когда подключён, и всегда первым (из России открывается только он).
func tunnelOrder(env *core.Env) []string {
	var r []string
	if cloudpubOn(env) {
		r = append(r, cloudpub.ID)
	}
	for _, id := range env.Cfg.List("tunnel.providers", tunnel.IDs()) {
		if id != cloudpub.ID {
			r = append(r, id)
		}
	}
	return withoutCF(env, r)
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
	n := 0
	if ac := accesses[a[0]]; ac != nil {
		n = len(ac.Links)
	}
	dropApp(a[0])
	tunMu.Unlock()
	if n > 0 {
		fmt.Fprintf(env.Out, "закрыто: %s (остановлено туннелей: %d)\n", a[0], n)
	} else {
		fmt.Fprintln(env.Out, "закрыто:", a[0])
	}
	return nil
}

func cmdRemoteStatus(ctx context.Context, env *core.Env, _ []string) error {
	for _, r := range remote.Load().Rules {
		fmt.Fprintf(env.Out, "WAN %s :%d до %s %s\n", r.App, r.Port, tz.LabelDate(r.Expires), r.Source)
	}
	tunMu.Lock()
	defer tunMu.Unlock()
	for app, a := range accesses {
		fmt.Fprintf(env.Out, "туннели %s до %s\n", app, tz.Label(a.Expiry))
		for _, ln := range a.summary() {
			fmt.Fprintf(env.Out, "  %s\n", ln)
		}
	}
	return nil
}

func cmdFWApply(ctx context.Context, env *core.Env, _ []string) error {
	s := remote.Load()
	s.Prune(time.Now())
	return remote.FWApply(s, wanIf(ctx, env), env.Out)
}
