// Package ipcheck: определяет "белый" или "серый" IPv4 у роутера.
// Алгоритм: адрес WAN (из RCI или из таблицы маршрутов) сравнивается
// с внешним адресом, который видят публичные сервисы. Совпадение и
// публичный диапазон => белый; частный/CGNAT диапазон или расхождение => серый.
package ipcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

var DefaultServices = []string{
	"https://api.ipify.org",
	"https://ipv4.icanhazip.com",
	"https://checkip.amazonaws.com",
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, RFC 6598
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
}

type Result struct {
	WAN      netip.Addr
	External netip.Addr
	White    bool
	Reason   string
	IPv6     []netip.Addr // глобальные IPv6 — тоже путь для удалённого доступа
}

func (r Result) String() string {
	kind := "СЕРЫЙ"
	if r.White {
		kind = "БЕЛЫЙ"
	}
	extStr := "не получен"
	if r.External.IsValid() {
		extStr = r.External.String()
	}
	s := fmt.Sprintf("IP: %s (WAN %s, снаружи %s) — %s", kind, r.WAN, extStr, r.Reason)
	if len(r.IPv6) > 0 {
		s += fmt.Sprintf("; глобальный IPv6: %v", r.IPv6)
	}
	return s
}

func IsPublic(a netip.Addr) bool {
	if !a.IsValid() || !a.Is4() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// LocalSourceIP — адрес, с которого ядро пойдёт в интернет (без отправки пакетов).
func LocalSourceIP() (netip.Addr, error) {
	c, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return netip.Addr{}, err
	}
	defer c.Close()
	ap, err := netip.ParseAddrPort(c.LocalAddr().String())
	return ap.Addr(), err
}

func External(ctx context.Context, hc *http.Client, services []string) (netip.Addr, error) {
	var lastErr error
	for _, u := range services {
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		if a, err := netip.ParseAddr(strings.TrimSpace(string(b))); err == nil {
			return a, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("нет ответа от сервисов")
	}
	return netip.Addr{}, lastErr
}

func GlobalIPv6() []netip.Addr {
	var out []netip.Addr
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err == nil && p.Addr().Is6() && p.Addr().IsGlobalUnicast() && !p.Addr().IsPrivate() {
			out = append(out, p.Addr())
		}
	}
	return out
}

// Check: wan может быть пустым — тогда берётся адрес исходящего маршрута.
func Check(ctx context.Context, wan netip.Addr, services []string) (Result, error) {
	var r Result
	if !wan.IsValid() {
		a, err := LocalSourceIP()
		if err != nil {
			return r, err
		}
		wan = a
	}
	r.WAN = wan
	r.IPv6 = GlobalIPv6()
	ext, err := External(ctx, &http.Client{Timeout: 5 * time.Second}, services)
	if err != nil {
		if !IsPublic(wan) {
			r.Reason = "на WAN частный/CGNAT адрес — провайдер за NAT (внешний IP не запрашивался/недоступен)"
			return r, nil
		}
		r.White = true
		r.Reason = "на WAN публичный диапазон (внешний IP временно недоступен — проверьте позже)"
		return r, nil
	}
	r.External = ext
	switch {
	case !IsPublic(wan):
		r.Reason = "на WAN частный/CGNAT адрес — провайдер за NAT"
	case wan != ext:
		r.Reason = "WAN и внешний адрес различаются (NAT провайдера или выход через VPN по умолчанию)"
	default:
		r.White = true
		r.Reason = "WAN совпадает с внешним адресом; входящие соединения возможны, если провайдер не фильтрует порты"
	}
	return r, nil
}
