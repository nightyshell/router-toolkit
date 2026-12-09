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
	"strings"
	"sync"
	"time"

	"github.com/OWNER/router-toolkit/internal/apps"
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/deps"
	"github.com/OWNER/router-toolkit/internal/ipcheck"
	"github.com/OWNER/router-toolkit/internal/remote"
	"github.com/OWNER/router-toolkit/internal/tunnel"
	"github.com/OWNER/router-toolkit/internal/webproxy"
)

type remoteMod struct{}

func init() { core.Register(remoteMod{}) }

func (remoteMod) Name() string { return "remote" }

var (
	tunMu    sync.Mutex
	sessions = map[string]*tunnel.Session{} // app -> session (живут в процессе демона)
	proxies  = map[string]*webproxy.Proxy{} // app -> прокси перед веб-приложением (туннель смотрит на него)
)

func (remoteMod) Commands() []core.Command {
	return []core.Command{
		{Name: "apps", Label: "Веб-приложения", Help: "известные веб-приложения и что из них запущено", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdApps},
		{Name: "open", Label: "Открыть доступ", Help: "open <app> [часы] [источник-CIDR]: белый IP — порт на WAN, серый — туннель", TG: true, Menu: "🔓 Удалённый доступ", Admin: true, Run: cmdOpen},
		{Name: "close", Label: "Закрыть доступ", Help: "close <app>", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdClose},
		{Name: "status", Label: "Открытые доступы", Help: "открытые доступы", TG: true, Menu: "🔓 Удалённый доступ", Run: cmdRemoteStatus},
		{Name: "tunnel-test", Help: "tunnel-test [провайдер|all]: поднять тестовый туннель к встроенной странице, проверить снаружи и закрыть", Run: cmdTunnelTest},
		{Name: "web-test", Help: "web-test <приложение|порт> <провайдер> [секунд]: открыть веб-интерфейс через прокси и туннель на время проверки", Run: cmdWebTest},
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
				_ = ss
				dropApp(app)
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
		nss, p, _, err := startTunnel(ctx, env, ss.Port, log.Writer())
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
			dropApp(app)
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
	for app := range sessions {
		dropApp(app)
	}
}

// dropApp останавливает туннель и прокси приложения (вызывать под tunMu).
func dropApp(app string) {
	if ss := sessions[app]; ss != nil {
		ss.Stop()
	}
	if px := proxies[app]; px != nil {
		px.Close()
	}
	delete(sessions, app)
	delete(proxies, app)
	delete(tunFails, app)
}

// accessURL — ссылка для пользователя: адрес туннеля плюс ключ доступа (если прокси с ключом).
func accessURL(app string, ss *tunnel.Session) string {
	return proxies[app].AccessURL(ss.URL)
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
	// Туннель смотрит не на приложение, а на небольшой прокси: веб-интерфейс Keenetic отвечает 403 на
	// 127.0.0.1 (нужен адрес домашней сети), а перед открытым в интернет интерфейсом нужен ключ доступа.
	target, err := webproxy.FindTarget(ctx, port)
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
	ss, p, note, err := startTunnel(ctx, env, px.Port, env.Out)
	if err != nil {
		px.Close()
		return err
	}
	tunMu.Lock()
	dropApp(app.ID)
	sessions[app.ID], proxies[app.ID], tunExpiry[app.ID] = ss, px, time.Now().Add(ttl)
	link := accessURL(app.ID, ss)
	tunMu.Unlock()
	fmt.Fprintf(env.Out, "✅ Доступ открыт до %s (способ: %s, поднялся за %s)\n\n%s\n\n", time.Now().Add(ttl).Format("15:04"), p.ID, ss.Took.Round(time.Second), link)
	if note != "" {
		fmt.Fprintln(env.Out, note)
	}
	if key != "" {
		fmt.Fprintln(env.Out, "🔑 В ссылке — одноразовый ключ: без него адрес ничего не покажет, так что случайный посетитель дальше заглушки не попадёт. "+
			"Откройте ссылку целиком один раз — браузер запомнит ключ. Не пересылайте её. Сам веб-интерфейс всё равно просит ваш логин и пароль.")
	} else {
		fmt.Fprintln(env.Out, "⚠️ Ключ доступа выключен (remote.gate = false): адрес открыт всем, кто его знает. Защищает только пароль приложения.")
	}
	fmt.Fprintf(env.Out, "Ограничения способа: %s\n", p.Limits)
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
func tunnelOrder(env *core.Env) []string {
	return env.Cfg.List("tunnel.providers", tunnel.IDs())
}

// startTunnel перебирает способы, пока один не даст адрес, который открывается снаружи.
// Адрес проверяем до 45 с своим резолвером (DNS нового имени появляется не сразу). Если Cloudflare сам
// сообщает, что соединение установлено (/ready), а имя пока не видно — считаем туннель рабочим и говорим об этом мягко.
func startTunnel(ctx context.Context, env *core.Env, port int, out io.Writer) (ss *tunnel.Session, p tunnel.Provider, note string, err error) {
	var tried []string
	for _, id := range tunnelOrder(env) {
		pr, ok := tunnel.Find(id)
		if !ok {
			continue
		}
		e := ensureTunnelDeps(ctx, pr, out)
		var s *tunnel.Session
		if e == nil {
			s, e = tunnel.Start(ctx, pr, port, 60*time.Second)
		}
		if e == nil {
			var verified bool
			verified, e = tunnel.WaitReachable(ctx, s, 45*time.Second)
			if e == nil && !verified {
				note = "ℹ️ Адрес только что создан и ещё не везде виден — если страница сразу не открывается, подождите минуту и обновите её."
			}
			if e != nil {
				s.Stop()
			}
		}
		if e != nil {
			why := tunnel.Short(e)
			if pr.Hint != "" && strings.Contains(why, "Cloudflare") {
				why += ". " + pr.Hint
			}
			tried = append(tried, id)
			fmt.Fprintf(out, "↪ Способ «%s» не подошёл: %s. Пробую следующий…\n", id, why)
			continue
		}
		return s, pr, note, nil
	}
	if len(tried) == 0 {
		return nil, tunnel.Provider{}, "", errors.New("нет ни одного способа открыть доступ (tunnel.providers)")
	}
	return nil, tunnel.Provider{}, "", errors.New("не получилось открыть доступ ни одним способом (" + strings.Join(tried, ", ") + "). Попробуйте позже или проверьте интернет на роутере")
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
	dropApp(a[0])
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
		fmt.Fprintf(env.Out, "туннель %s %s %s до %s\n", app, ss.Provider, accessURL(app, ss), tunExpiry[app].Format("15:04"))
	}
	return nil
}

func cmdFWApply(ctx context.Context, env *core.Env, _ []string) error {
	s := remote.Load()
	s.Prune(time.Now())
	return remote.FWApply(s, wanIf(ctx, env), env.Out)
}
