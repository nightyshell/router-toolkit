package netrules

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// StaticRoute — пользовательский статический маршрут (IPv4 или IPv6) из running-config.
type StaticRoute struct {
	IPv6      bool
	Dest      string
	Gateway   string
	Interface string
	Auto      bool
	Comment   string
	RawLine   string
}

// DomainList — список доменов/адресов `object-group fqdn <name>` (KeeneticOS 5.x).
type DomainList struct {
	Name        string
	Entries     []string
	DomainCount int
	IPv4Count   int
	IPv6Count   int
}

// DNSRoute — правило маршрутизации по списку доменов (`dns-proxy route` / `dns-routing`).
type DNSRoute struct {
	Enabled   bool
	ListName  string
	Interface string
	Gateway   string
	Auto      bool
	Exclusive bool
	RawLine   string
}

// ParseRouting извлекает статические маршруты IPv4/IPv6, списки `object-group fqdn` и маршруты DNS.
func ParseRouting(cfg string) ([]StaticRoute, []DomainList, []DNSRoute) {
	var routes []StaticRoute
	var lists []DomainList
	var dnsRoutes []DNSRoute

	var curList *DomainList

	flushList := func() {
		if curList != nil {
			lists = append(lists, *curList)
			curList = nil
		}
	}

	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || trim == "!" {
			if trim == "!" {
				flushList()
			}
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		f := strings.Fields(trim)
		if !indented {
			flushList()
		}
		if curList != nil && indented {
			if len(f) >= 2 && f[0] == "include" {
				entry := f[1]
				curList.Entries = append(curList.Entries, entry)
				classifyFQDNEntry(curList, entry)
			}
			continue
		}
		// object-group fqdn <name>
		if !indented && len(f) >= 3 && f[0] == "object-group" && f[1] == "fqdn" {
			curList = &DomainList{Name: f[2]}
			continue
		}
		// ip route / ipv6 route
		if !indented && len(f) >= 4 && (f[0] == "ip" || f[0] == "ipv6") && f[1] == "route" {
			sr := StaticRoute{IPv6: f[0] == "ipv6", RawLine: trim}
			if sr.IPv6 {
				sr.Dest = f[2]
				parseRouteTail(&sr, f[3:])
			} else if strings.Contains(f[2], "/") {
				sr.Dest = f[2]
				parseRouteTail(&sr, f[3:])
			} else if len(f) >= 5 {
				sr.Dest = f[2] + " " + f[3]
				parseRouteTail(&sr, f[4:])
			}
			routes = append(routes, sr)
			continue
		}
		// dns-proxy route <group> <iface> [gw] [auto] [exclusive]
		// или dns-routing ...
		if !indented && ((len(f) >= 4 && f[0] == "dns-proxy" && f[1] == "route") || (len(f) >= 3 && f[0] == "dns-routing")) {
			idx := 2
			if f[0] == "dns-routing" {
				idx = 1
			}
			dr := DNSRoute{Enabled: true, ListName: f[idx], RawLine: trim}
			if idx+1 < len(f) {
				dr.Interface = f[idx+1]
			}
			for _, tok := range f[idx+2:] {
				switch tok {
				case "auto":
					dr.Auto = true
				case "exclusive":
					dr.Exclusive = true
				case "disabled":
					dr.Enabled = false
				default:
					if _, err := netip.ParseAddr(tok); err == nil {
						dr.Gateway = tok
					}
				}
			}
			dnsRoutes = append(dnsRoutes, dr)
		}
	}
	flushList()
	return routes, lists, dnsRoutes
}

func classifyFQDNEntry(dl *DomainList, entry string) {
	if p, err := netip.ParsePrefix(entry); err == nil {
		if p.Addr().Is4() {
			dl.IPv4Count++
		} else {
			dl.IPv6Count++
		}
		return
	}
	if a, err := netip.ParseAddr(entry); err == nil {
		if a.Is4() {
			dl.IPv4Count++
		} else {
			dl.IPv6Count++
		}
		return
	}
	dl.DomainCount++
}

func parseRouteTail(sr *StaticRoute, tail []string) {
	for i := 0; i < len(tail); i++ {
		tok := tail[i]
		switch tok {
		case "auto":
			sr.Auto = true
		case "reject", "blackhole":
			sr.Interface = tok
		default:
			if strings.HasPrefix(tok, "!") {
				sr.Comment = strings.TrimSpace(strings.TrimPrefix(strings.Join(tail[i:], " "), "!"))
				return
			}
			if _, err := netip.ParseAddr(tok); err == nil && sr.Gateway == "" {
				sr.Gateway = tok
			} else if sr.Interface == "" {
				sr.Interface = tok
			}
		}
	}
}

// AddDomainEntryCmds добавляет домен/IP/подсеть в `object-group fqdn`.
func AddDomainEntryCmds(listName, entry string) ([]string, error) {
	ln, en := sanitizeToken(listName), sanitizeToken(entry)
	if ln == "" || en == "" {
		return nil, errors.New("укажите имя списка и домен/IP")
	}
	return []string{"object-group fqdn " + ln, "include " + en, "exit", "system configuration save"}, nil
}

// DelDomainEntryCmds удаляет запись из `object-group fqdn`.
func DelDomainEntryCmds(listName, entry string) ([]string, error) {
	ln, en := sanitizeToken(listName), sanitizeToken(entry)
	if ln == "" || en == "" {
		return nil, errors.New("укажите имя списка и запись для удаления")
	}
	return []string{"object-group fqdn " + ln, "no include " + en, "exit", "system configuration save"}, nil
}

// AddDNSRouteCmds добавляет правило маршрутизации по списку доменов.
func AddDNSRouteCmds(r DNSRoute) ([]string, error) {
	if r.ListName == "" || r.Interface == "" {
		return nil, errors.New("укажите список доменов и интерфейс")
	}
	line := fmt.Sprintf("dns-proxy route %s %s", sanitizeToken(r.ListName), sanitizeToken(r.Interface))
	if r.Gateway != "" {
		line += " " + sanitizeToken(r.Gateway)
	}
	if r.Auto {
		line += " auto"
	}
	if r.Exclusive {
		line += " exclusive"
	}
	return []string{line, "system configuration save"}, nil
}

// DelDNSRouteCmds удаляет правило маршрутизации DNS.
func DelDNSRouteCmds(r DNSRoute) ([]string, error) {
	if strings.TrimSpace(r.RawLine) == "" {
		return nil, errors.New("не указано правило маршрута DNS")
	}
	return []string{"no " + strings.TrimSpace(r.RawLine), "system configuration save"}, nil
}

// ActiveRoute6 — запись активной таблицы IPv6 из GET /rci/show/ipv6/route ({"route6": [...]}).
type ActiveRoute6 struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface"`
	Metric      int    `json:"metric"`
	Flags       string `json:"flags"`
}

// ParseIPv6Routes разбирает ответ GET /rci/show/ipv6/route.
func ParseIPv6Routes(raw []byte) []ActiveRoute6 {
	if len(raw) == 0 {
		return nil
	}
	var wrap struct {
		Route6 []ActiveRoute6 `json:"route6"`
	}
	if json.Unmarshal(raw, &wrap) == nil && len(wrap.Route6) > 0 {
		return wrap.Route6
	}
	var arr []ActiveRoute6
	if json.Unmarshal(raw, &arr) == nil {
		return arr
	}
	return nil
}
