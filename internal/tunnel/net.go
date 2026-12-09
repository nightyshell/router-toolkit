package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Имя нового туннеля (особенно *.trycloudflare.com) появляется в DNS не сразу, а DNS роутера (127.0.0.1:53)
// кэширует отрицательный ответ. Поэтому проверку «открывается ли адрес снаружи» делаем со своим резолвером:
// сначала напрямую 1.1.1.1 / 8.8.8.8 (UDP, затем TCP), и только потом системный.
var dnsServers = []struct{ Net, Addr string }{
	{"udp", "1.1.1.1:53"}, {"udp", "8.8.8.8:53"}, {"tcp", "1.1.1.1:53"}, {"tcp", "8.8.8.8:53"},
}

// Lookup резолвит имя своим резолвером, затем системным. Возвращает IPv4 раньше IPv6.
func Lookup(ctx context.Context, host string) ([]string, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []string{host}, nil
	}
	var last error
	for _, s := range dnsServers {
		s := s
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, s.Net, s.Addr)
		}}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ips, err := r.LookupHost(cctx, host)
		cancel()
		if err == nil && len(ips) > 0 {
			return sortV4(ips), nil
		}
		last = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err == nil && len(ips) > 0 {
		return sortV4(ips), nil
	}
	if last == nil {
		last = err
	}
	// На роутере обычный DNS (UDP/TCP 53) для некоторых зон, например *.trycloudflare.com, отвечает
	// «нет такого имени», хотя через DNS-over-HTTPS имя видно. Поэтому последняя попытка — DoH.
	if ips := lookupDoH(ctx, host); len(ips) > 0 {
		return sortV4(ips), nil
	}
	return nil, last
}

// lookupDoH — A-записи через DNS-over-HTTPS (cloudflare-dns.com, dns.google).
func lookupDoH(ctx context.Context, host string) []string {
	hc := &http.Client{Timeout: 6 * time.Second}
	for _, base := range []string{"https://cloudflare-dns.com/dns-query", "https://dns.google/resolve"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?type=A&name="+url.QueryEscape(host), nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := hc.Do(req)
		if err != nil {
			continue
		}
		var d struct {
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			} `json:"Answer"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&d)
		resp.Body.Close()
		if err != nil {
			continue
		}
		var ips []string
		for _, a := range d.Answer {
			if a.Type == 1 && net.ParseIP(a.Data) != nil {
				ips = append(ips, a.Data)
			}
		}
		if len(ips) > 0 {
			return ips
		}
	}
	return nil
}

func sortV4(ips []string) []string {
	var v4, v6 []string
	for _, s := range ips {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}
	return append(v4, v6...)
}

// Client — HTTP-клиент с нашим резолвером (TLS-имя берётся из URL, как обычно).
func Client() *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := Lookup(ctx, host)
				if err != nil {
					return nil, err
				}
				var last error
				for _, ip := range ips {
					c, err := d.DialContext(ctx, network, net.JoinHostPort(ip, port))
					if err == nil {
						return c, nil
					}
					last = err
				}
				return nil, last
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ErrNoName — имя туннеля пока не резолвится (для нового адреса это нормально в первые минуты).
var ErrNoName = errors.New("имя адреса ещё не появилось в DNS")

// EdgeReady: у cloudflared — свой признак «соединение с Cloudflare установлено»: GET <metrics>/ready → 200.
func (s *Session) EdgeReady(ctx context.Context) bool {
	if s == nil || s.metrics == "" {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, "http://"+s.metrics+"/ready", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func metricsOf(args []string) string {
	for i, a := range args {
		if a == "--metrics" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// freeAddr — свободный локальный адрес 127.0.0.1:порт (для --metrics: «:0» не позволяет узнать порт).
func freeAddr() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "127.0.0.1:0"
	}
	defer ln.Close()
	return ln.Addr().String()
}

// WaitReachable ждёт, пока адрес туннеля начнёт открываться снаружи (до total). verified=false без ошибки —
// «мягкий» исход: туннель по данным самого клиента работает, но имя ещё не видно в DNS.
func WaitReachable(ctx context.Context, s *Session, total time.Duration) (verified bool, err error) {
	hc := Client()
	deadline := time.Now().Add(total)
	var last error
	for {
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err := Probe(pctx, hc, s.URL)
		cancel()
		if err == nil {
			return true, nil
		}
		last = err
		if !s.Alive() {
			return false, fmt.Errorf("%s: клиент туннеля завершился", s.Provider)
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	if errors.Is(last, ErrNoName) && s.EdgeReady(ctx) {
		return false, nil
	}
	return false, last
}

// Short — короткая причина простыми словами.
func Short(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNoName):
		return "адрес ещё не появился в DNS"
	case strings.Contains(err.Error(), "HTTP 530"):
		return "Cloudflare не видит туннель (часто так бывает, когда провайдер режет соединения с Cloudflare)"
	case strings.Contains(err.Error(), "клиент завершился"):
		return "сервис сразу оборвал соединение (бывает при лимитах бесплатного тарифа после нескольких запусков подряд или при сбое сервиса)"
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timeout"):
		return "адрес не ответил вовремя"
	}
	return textxTrunc(err.Error(), 120)
}

func textxTrunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
