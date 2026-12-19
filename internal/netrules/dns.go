// Package netrules — разбор конфигурации и генерация команд ndmc для 6 подразделов
// «🛡 Сетевые правила» в KeeneticOS 5.1: Интернет-фильтры, Межсетевой экран,
// Переадресация портов, Маршрутизация (+ маршруты DNS), Доменное имя (DDNS),
// Контроль доступа Wi-Fi.
// Никаких /rci/parse и записи через RCI: только чтение running-config / GET /rci/show
// и запись через ndmc + system configuration save.
package netrules

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// DNSServerType — тип DNS-сервера в профиле KeeneticOS 5.1.
type DNSServerType string

const (
	DNSIPv4 DNSServerType = "ipv4" // По умолчанию (IPv4)
	DNSIPv6 DNSServerType = "ipv6" // IPv6
	DNSDOT  DNSServerType = "dot"  // DNS-over-TLS
	DNSDOH  DNSServerType = "doh"  // DNS-over-HTTPS
)

type DNSServer struct {
	Type      DNSServerType
	Address   string // IP (для IPv4/IPv6/DoT) или URL https://... (для DoH)
	TLSDomain string // для DoT (sni)
	SPKI      string // опциональная подпись SPKI (DoT/DoH)
	Domain    string // опциональный фильтр по домену
	Interface string // "" = Любой интерфейс
}

type DNSProfile struct {
	Name    string // "Системный" для базового dns-proxy или имя пользовательского профиля
	Transit bool   // пропускать транзитные DNS-запросы
	Servers []DNSServer
}

// ParseDNSProfiles извлекает профили DNS и серверы из `show running-config`.
func ParseDNSProfiles(cfg string) []DNSProfile {
	sys := DNSProfile{Name: "Системный"}
	byName := map[string]*DNSProfile{"Системный": &sys}
	order := []string{"Системный"}

	getProf := func(name string) *DNSProfile {
		if name == "" {
			return &sys
		}
		if p, ok := byName[name]; ok {
			return p
		}
		p := &DNSProfile{Name: name}
		byName[name] = p
		order = append(order, name)
		return p
	}

	var curProf string
	inDNSProxy := false

	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "!") {
			if trim == "!" {
				inDNSProxy = false
				curProf = ""
			}
			continue
		}
		indented := len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t')
		if !indented {
			inDNSProxy = false
			curProf = ""
		}
		f := strings.Fields(trim)
		if len(f) == 0 {
			continue
		}
		// Глобальные ip/ipv6 name-server
		if !indented && len(f) >= 3 && (f[0] == "ip" || f[0] == "ipv6") && f[1] == "name-server" {
			t := DNSIPv4
			if f[0] == "ipv6" {
				t = DNSIPv6
			}
			srv := DNSServer{Type: t, Address: f[2]}
			for i := 3; i < len(f); i++ {
				if f[i] == "on" && i+1 < len(f) {
					srv.Interface = f[i+1]
					i++
				} else if srv.Domain == "" {
					srv.Domain = f[i]
				}
			}
			sys.Servers = append(sys.Servers, srv)
			continue
		}
		if !indented && f[0] == "dns-proxy" {
			inDNSProxy = true
			if len(f) >= 3 && f[1] == "profile" {
				curProf = f[2]
				getProf(curProf)
				continue
			}
			// Однострочная форма: dns-proxy tls upstream ... / dns-proxy https upstream ...
			if len(f) >= 2 {
				parseDNSProxyLine(getProf(""), f[1:])
			}
			continue
		}
		if inDNSProxy && indented {
			parseDNSProxyLine(getProf(curProf), f)
		}
	}

	out := make([]DNSProfile, 0, len(order))
	for _, k := range order {
		out = append(out, *byName[k])
	}
	return out
}

func parseDNSProxyLine(p *DNSProfile, f []string) {
	if len(f) == 0 {
		return
	}
	switch f[0] {
	case "transit":
		p.Transit = true
	case "name-server":
		if len(f) < 2 {
			return
		}
		t := DNSIPv4
		if a, err := netip.ParseAddr(f[1]); err == nil && a.Is6() {
			t = DNSIPv6
		}
		srv := DNSServer{Type: t, Address: f[1]}
		parseDNSOpts(&srv, f[2:])
		p.Servers = append(p.Servers, srv)
	case "tls":
		if len(f) >= 3 && f[1] == "upstream" {
			srv := DNSServer{Type: DNSDOT, Address: f[2]}
			parseDNSOpts(&srv, f[3:])
			p.Servers = append(p.Servers, srv)
		}
	case "https":
		if len(f) >= 3 && f[1] == "upstream" {
			srv := DNSServer{Type: DNSDOH, Address: f[2]}
			parseDNSOpts(&srv, f[3:])
			p.Servers = append(p.Servers, srv)
		}
	}
}

func parseDNSOpts(srv *DNSServer, args []string) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "sni":
			if i+1 < len(args) {
				srv.TLSDomain = args[i+1]
				i++
			}
		case "spki":
			if i+1 < len(args) {
				srv.SPKI = args[i+1]
				i++
			}
		case "domain":
			if i+1 < len(args) {
				srv.Domain = args[i+1]
				i++
			}
		case "interface", "on":
			if i+1 < len(args) {
				srv.Interface = args[i+1]
				i++
			}
		}
	}
}

// AddDNSServerCmds строит команды ndmc для добавления DNS-сервера.
func AddDNSServerCmds(profile string, s DNSServer) ([]string, error) {
	addr := strings.TrimSpace(s.Address)
	if addr == "" || strings.ContainsAny(addr, " \t\r\n") {
		return nil, errors.New("укажите корректный IP или URL DNS-сервера")
	}
	var line string
	switch s.Type {
	case DNSIPv4:
		a, err := netip.ParseAddr(addr)
		if err != nil || !a.Is4() {
			return nil, errors.New("ожидается IPv4-адрес")
		}
		line = "ip name-server " + addr
		if s.Domain != "" {
			line += " " + sanitizeToken(s.Domain)
		}
		if s.Interface != "" {
			line += " on " + sanitizeToken(s.Interface)
		}
	case DNSIPv6:
		a, err := netip.ParseAddr(addr)
		if err != nil || !a.Is6() {
			return nil, errors.New("ожидается IPv6-адрес")
		}
		line = "ipv6 name-server " + addr
		if s.Domain != "" {
			line += " " + sanitizeToken(s.Domain)
		}
		if s.Interface != "" {
			line += " on " + sanitizeToken(s.Interface)
		}
	case DNSDOT:
		if _, err := netip.ParseAddr(addr); err != nil {
			return nil, errors.New("для DoT укажите IP-адрес сервера")
		}
		line = "dns-proxy tls upstream " + addr
		if s.TLSDomain != "" {
			line += " sni " + sanitizeToken(s.TLSDomain)
		}
		if s.SPKI != "" {
			line += " spki " + sanitizeToken(s.SPKI)
		}
		if s.Domain != "" {
			line += " domain " + sanitizeToken(s.Domain)
		}
		if s.Interface != "" {
			line += " interface " + sanitizeToken(s.Interface)
		}
	case DNSDOH:
		if !strings.HasPrefix(addr, "https://") {
			return nil, errors.New("для DoH укажите URL, начинающийся с https://")
		}
		line = "dns-proxy https upstream " + addr
		if s.SPKI != "" {
			line += " spki " + sanitizeToken(s.SPKI)
		}
		if s.Domain != "" {
			line += " domain " + sanitizeToken(s.Domain)
		}
		if s.Interface != "" {
			line += " interface " + sanitizeToken(s.Interface)
		}
	default:
		return nil, fmt.Errorf("неизвестный тип DNS-сервера %q", s.Type)
	}
	if profile != "" && profile != "Системный" {
		return []string{"dns-proxy profile " + sanitizeToken(profile), line, "exit", "system configuration save"}, nil
	}
	return []string{line, "system configuration save"}, nil
}

// DelDNSServerCmds строит команды ndmc для удаления DNS-сервера.
func DelDNSServerCmds(profile string, s DNSServer) ([]string, error) {
	addr := strings.TrimSpace(s.Address)
	if addr == "" {
		return nil, errors.New("не указан адрес DNS-сервера")
	}
	var line string
	switch s.Type {
	case DNSIPv4:
		line = "no ip name-server " + addr
	case DNSIPv6:
		line = "no ipv6 name-server " + addr
	case DNSDOT:
		line = "no dns-proxy tls upstream " + addr
	case DNSDOH:
		line = "no dns-proxy https upstream " + addr
	default:
		return nil, fmt.Errorf("неизвестный тип DNS-сервера %q", s.Type)
	}
	if profile != "" && profile != "Системный" {
		return []string{"dns-proxy profile " + sanitizeToken(profile), line, "exit", "system configuration save"}, nil
	}
	return []string{line, "system configuration save"}, nil
}

func (t DNSServerType) Label() string {
	switch t {
	case DNSIPv4:
		return "По умолчанию (IPv4)"
	case DNSIPv6:
		return "IPv6"
	case DNSDOT:
		return "DNS-over-TLS"
	case DNSDOH:
		return "DNS-over-HTTPS"
	default:
		return string(t)
	}
}

func sanitizeToken(s string) string {
	s = strings.TrimSpace(s)
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' || r == ';' {
			return -1
		}
		return r
	}, s)
}

func sanitizeDesc(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, `"`, "")
	return s
}
