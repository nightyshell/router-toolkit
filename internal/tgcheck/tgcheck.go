// Package tgcheck: проверка доступа к Telegram (Bot API и подсети из
// https://core.telegram.org/resources/cidr.txt) и выбор рабочего маршрута
// по цепочке: direct -> другие интерфейсы -> локальные прокси установленных
// утилит -> WARP. Первый успешный маршрут запоминается.
package tgcheck

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/netx"
)

const CIDRURL = "https://core.telegram.org/resources/cidr.txt"

// Встроенная копия списка (снята 2026-12-03); обновляется из CIDRURL при доступе.
var BuiltinCIDR = []string{
	"91.108.56.0/22", "91.108.4.0/22", "91.108.8.0/22", "91.108.16.0/22",
	"91.108.12.0/22", "149.154.160.0/20", "91.105.192.0/23", "91.108.20.0/22",
	"185.76.151.0/24", "2001:b28:f23d::/48", "2001:b28:f23f::/48",
	"2001:67c:4e8::/48", "2001:b28:f23c::/48", "2a0a:f280::/32",
}

type Probe struct {
	Route   netx.Route
	OK      bool
	Latency time.Duration
	Err     string
}

func (p Probe) String() string {
	if p.OK {
		return fmt.Sprintf("✅ %-28s %v", p.Route, p.Latency.Round(time.Millisecond))
	}
	return fmt.Sprintf("❌ %-28s %s", p.Route, p.Err)
}

// ProbeRoute: TLS-рукопожатие с api.telegram.org:443 и HTTP-запрос к Bot API
// (без токена — ожидаем любой HTTP-ответ, это доказывает сквозной доступ).
//
// Проба жёстко ограничена по времени (ProbeMax): любая зависшая стадия (прокси принял TCP и молчит, DNS,
// рукопожатие) даёт «❌ таймаут», а не вечное ожидание. Так цикл бота не может «замолчать» на выборе маршрута.
func ProbeRoute(ctx context.Context, r netx.Route) Probe {
	ctx, cancel := context.WithTimeout(ctx, ProbeMax)
	defer cancel()
	ch := make(chan Probe, 1)
	go func() {
		defer func() {
			if e := recover(); e != nil {
				ch <- Probe{Route: r, Err: fmt.Sprintf("внутренняя ошибка пробы: %v", e)}
			}
		}()
		ch <- probeRoute(ctx, r)
	}()
	select {
	case p := <-ch:
		return p
	case <-ctx.Done():
		return Probe{Route: r, Err: "таймаут пробы (" + ProbeMax.String() + "): соединение не отвечает"}
	}
}

// ProbeMax — предел времени одной пробы маршрута.
var ProbeMax = 15 * time.Second

// Trace — необязательный вывод хода выбора маршрута (в бота — в журнал).
var Trace func(format string, a ...any)

func probeRoute(ctx context.Context, r netx.Route) Probe {
	p := Probe{Route: r}
	dial, err := r.Dialer()
	if err != nil {
		p.Err = err.Error()
		return p
	}
	start := time.Now()
	conn, err := dial(ctx, "tcp", "api.telegram.org:443")
	if err != nil {
		p.Err = short(err)
		return p
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // ctx завершён — разблокировать чтение/рукопожатие
	defer stop()
	tc := tls.Client(conn, &tls.Config{ServerName: "api.telegram.org"})
	tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		p.Err = "TLS: " + short(err)
		return p
	}
	fmt.Fprintf(tc, "HEAD /bot/getMe HTTP/1.1\r\nHost: api.telegram.org\r\nConnection: close\r\n\r\n")
	line, err := bufio.NewReader(tc).ReadString('\n')
	tc.Close()
	if err != nil || !strings.HasPrefix(line, "HTTP/") {
		p.Err = "HTTP: " + short(err)
		return p
	}
	p.OK, p.Latency = true, time.Since(start)
	return p
}

// ProbeCIDR: TCP-коннект к одному адресу из каждой подсети (DC Telegram), порт 443.
func ProbeCIDR(ctx context.Context, r netx.Route, cidrs []string) map[string]bool {
	dial, err := r.Dialer()
	res := map[string]bool{}
	if err != nil {
		return res
	}
	for _, c := range cidrs {
		pfx, err := netip.ParsePrefix(c)
		if err != nil || !pfx.Addr().Is4() {
			continue
		}
		a := pfx.Addr().Next().Next().Next().Next().Next().Next().Next().Next().Next().Next() // .10 в подсети
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := dial(cctx, "tcp", net.JoinHostPort(a.String(), "443"))
		cancel()
		res[c] = err == nil
		if conn != nil {
			conn.Close()
		}
	}
	return res
}

// FetchCIDR — свежий список подсетей через рабочий маршрут, с откатом на встроенный.
func FetchCIDR(ctx context.Context, r netx.Route, cache string) []string {
	hc, err := netx.HTTPClient(r, 15*time.Second)
	if err == nil {
		req, _ := http.NewRequestWithContext(ctx, "GET", CIDRURL, nil)
		if resp, err := hc.Do(req); err == nil {
			var out []string
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				if _, err := netip.ParsePrefix(strings.TrimSpace(sc.Text())); err == nil {
					out = append(out, strings.TrimSpace(sc.Text()))
				}
			}
			resp.Body.Close()
			if len(out) > 0 {
				os.WriteFile(cache, []byte(strings.Join(out, "\n")+"\n"), 0644)
				return out
			}
		}
	}
	if b, err := os.ReadFile(cache); err == nil {
		return strings.Fields(string(b))
	}
	return BuiltinCIDR
}

// Candidates собирает цепочку: configured, затем preferred (обычно iface:<WAN>),
// затем direct, поднятые интерфейсы (кроме lo/br*; предпочитаемый WAN не отфильтровывается),
// затем локальные прокси.
func Candidates(configured []string, preferred []string, proxies []string) []netx.Route {
	seen := map[string]bool{}
	var out []netx.Route
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, netx.Route(s))
		}
	}
	for _, s := range configured {
		add(s)
	}
	for _, s := range preferred {
		add(s)
	}
	add("direct")
	skipExempt := map[string]bool{}
	for _, s := range preferred {
		if n, ok := strings.CutPrefix(s, "iface:"); ok {
			skipExempt[n] = true
		}
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		n := i.Name
		// Эвристика: мосты LAN и служебные ra*/dummy не считаем выходом.
		// Исключение: Linux-имя, уже выбранное как WAN (WifiStation может называться ra*/apcli*).
		if !skipExempt[n] && (strings.HasPrefix(n, "br") || strings.HasPrefix(n, "ra") || strings.HasPrefix(n, "dummy")) {
			continue
		}
		if addrs, _ := i.Addrs(); len(addrs) == 0 {
			continue
		}
		add("iface:" + n)
	}
	for _, p := range proxies {
		add(p)
	}
	return out
}

// Select возвращает первый рабочий маршрут и все результаты проб.
func Select(ctx context.Context, routes []netx.Route) (netx.Route, []Probe) {
	var probes []Probe
	if Trace != nil {
		Trace("tg: проверяю маршруты до api.telegram.org (%d шт.)", len(routes))
	}
	for _, r := range routes {
		if ctx.Err() != nil {
			break
		}
		p := ProbeRoute(ctx, r)
		probes = append(probes, p)
		if Trace != nil {
			Trace("tg probe %s", p)
		}
		if p.OK {
			return r, probes
		}
	}
	return "", probes
}

func short(err error) string {
	if err == nil {
		return "нет ответа"
	}
	s := err.Error()
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
