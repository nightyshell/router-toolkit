package netrules

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// PortFwdRule — правило переадресации портов (ip static / ipv6 static).
type PortFwdRule struct {
	IPv6        bool
	Enabled     bool
	Description string
	InIface     string
	Proto       string // tcp | udp | tcpudp
	OpenPort    string // "8080" или диапазон "8000:8010" / "8000-8010"
	Target      string // IP/MAC клиента или "this" (сам Keenetic)
	ToPort      string // целевой порт (пусто = совпадает с OpenPort)
	Schedule    string
	RawLine     string
}

// UPnPRule — открытый порт по UPnP (из GET /rci/show/upnp/redirect).
type UPnPRule struct {
	Proto    string
	ExtPort  int
	IntIP    string
	IntPort  int
	Desc     string
	Duration int
}

// ParsePortFwd извлекает правила `ip static` и `ipv6 static` из `show running-config`.
func ParsePortFwd(cfg string) []PortFwdRule {
	var out []PortFwdRule
	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "!") {
			continue
		}
		f := strings.Fields(trim)
		if len(f) < 5 {
			continue
		}
		if (f[0] != "ip" && f[0] != "ipv6") || f[1] != "static" {
			continue
		}
		r := PortFwdRule{
			IPv6:    f[0] == "ipv6",
			Enabled: true,
			RawLine: trim,
		}
		// Типовой формат KeeneticOS: ip static <proto> <iface> <open-port|range> <dst> [<to-port>] [schedule X] [description "..."]
		i := 2
		if f[i] == "tcp" || f[i] == "udp" || f[i] == "tcpudp" {
			r.Proto = f[i]
			i++
		} else {
			r.Proto = "tcpudp"
		}
		if i < len(f) {
			r.InIface = f[i]
			i++
		}
		if i < len(f) {
			if f[i] == "thru" && i+2 < len(f) {
				r.OpenPort = f[i+1] + "-" + f[i+2]
				i += 3
			} else {
				r.OpenPort = f[i]
				i++
			}
		}
		if i < len(f) {
			r.Target = f[i]
			i++
		}
		if i < len(f) && f[i] != "description" && f[i] != "schedule" && f[i] != "disabled" {
			r.ToPort = f[i]
			i++
		}
		for ; i < len(f); i++ {
			switch f[i] {
			case "disabled":
				r.Enabled = false
			case "schedule":
				if i+1 < len(f) {
					r.Schedule = f[i+1]
					i++
				}
			case "description":
				if i+1 < len(f) {
					r.Description = strings.Trim(strings.Join(f[i+1:], " "), `"`)
					i = len(f)
				}
			}
		}
		out = append(out, r)
	}
	return out
}

// ParseUPnP разбирает ответ GET /rci/show/upnp/redirect.
func ParseUPnP(raw []byte) []UPnPRule {
	if len(raw) == 0 {
		return nil
	}
	var arr []struct {
		Protocol string `json:"protocol"`
		ExtPort  int    `json:"external-port"`
		IntIP    string `json:"internal-ip"`
		IntPort  int    `json:"internal-port"`
		Desc     string `json:"description"`
		Duration int    `json:"duration"`
	}
	if json.Unmarshal(raw, &arr) != nil {
		// Возможен объект {"redirect": [...]}
		var wrap struct {
			Redirect json.RawMessage `json:"redirect"`
		}
		if json.Unmarshal(raw, &wrap) != nil || json.Unmarshal(wrap.Redirect, &arr) != nil {
			return nil
		}
	}
	out := make([]UPnPRule, 0, len(arr))
	for _, x := range arr {
		out = append(out, UPnPRule{
			Proto: x.Protocol, ExtPort: x.ExtPort, IntIP: x.IntIP, IntPort: x.IntPort, Desc: x.Desc, Duration: x.Duration,
		})
	}
	return out
}

// AddPortFwdCmds строит команды ndmc для добавления правила переадресации.
func AddPortFwdCmds(r PortFwdRule) ([]string, error) {
	if r.InIface == "" || r.OpenPort == "" || r.Target == "" {
		return nil, errors.New("укажите входной интерфейс, открытый порт и назначение")
	}
	proto := sanitizeToken(strings.ToLower(r.Proto))
	if proto == "" {
		proto = "tcp"
	}
	pfx := "ip static"
	if r.IPv6 {
		pfx = "ipv6 static"
	}
	portPart := sanitizeToken(r.OpenPort)
	if a, b, ok := strings.Cut(portPart, "-"); ok {
		portPart = "thru " + a + " " + b
	}
	line := fmt.Sprintf("%s %s %s %s %s", pfx, proto, sanitizeToken(r.InIface), portPart, sanitizeToken(r.Target))
	if r.ToPort != "" {
		line += " " + sanitizeToken(r.ToPort)
	}
	if r.Schedule != "" {
		line += " schedule " + sanitizeToken(r.Schedule)
	}
	if d := sanitizeDesc(r.Description); d != "" {
		line += ` description "` + d + `"`
	}
	return []string{line, "system configuration save"}, nil
}

// DelPortFwdCmds удаляет правило по RawLine.
func DelPortFwdCmds(r PortFwdRule) ([]string, error) {
	if strings.TrimSpace(r.RawLine) == "" {
		return nil, errors.New("не указано правило для удаления")
	}
	return []string{"no " + strings.TrimSpace(r.RawLine), "system configuration save"}, nil
}
