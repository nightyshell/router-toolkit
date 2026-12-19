package netrules

import (
	"errors"
	"fmt"
	"strings"
)

// FWRule — одно правило межсетевого экрана (IPv4 или IPv6) в KeeneticOS.
type FWRule struct {
	ACL         string // имя access-list
	Interface   string // к какому интерфейсу привязан (если найдено)
	Direction   string // in | out
	IPv6        bool
	Priority    int    // порядковый номер в списке (1-based)
	Enabled     bool   // true, если нет флага disabled
	Action      string // "permit" | "deny"
	Proto       string // ip | ipv6 | tcp | udp | icmp | ...
	Src         string // адрес/подсеть или any
	SrcPort     string
	Dst         string
	DstPort     string
	Description string
	Schedule    string
	RawLine     string // исходная строка правила (для точного удаления)
}

// ParseFirewall извлекает правила access-list (IPv4 и IPv6) и их привязки к интерфейсам.
func ParseFirewall(cfg string) []FWRule {
	// 1. Привязки access-list → интерфейс + направление
	type binding struct{ iface, dir string }
	binds := map[string]binding{}
	var curIface string

	// 2. Правила по ACL
	var rules []FWRule
	var curACL string
	var curV6 bool
	aclSeq := map[string]int{}

	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || trim == "!" {
			if trim == "!" {
				curIface = ""
				curACL = ""
			}
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		f := strings.Fields(trim)
		if !indented {
			curIface = ""
			curACL = ""
			if len(f) >= 2 && f[0] == "interface" {
				curIface = f[1]
			} else if len(f) >= 2 && f[0] == "access-list" {
				curACL, curV6 = f[1], false
			} else if len(f) >= 3 && f[0] == "ipv6" && f[1] == "access-list" {
				curACL, curV6 = f[2], true
			}
			continue
		}
		if curIface != "" && len(f) >= 4 && (f[0] == "ip" || f[0] == "ipv6") && f[1] == "access-group" {
			key := f[0] + ":" + f[2]
			binds[key] = binding{iface: curIface, dir: f[3]}
			continue
		}
		if curACL != "" && len(f) >= 3 && (f[0] == "permit" || f[0] == "deny") {
			aclKey := "ip:" + curACL
			if curV6 {
				aclKey = "ipv6:" + curACL
			}
			aclSeq[aclKey]++
			r := parseFWLine(curACL, curV6, aclSeq[aclKey], trim, f)
			rules = append(rules, r)
		}
	}

	for i := range rules {
		aclKey := "ip:" + rules[i].ACL
		if rules[i].IPv6 {
			aclKey = "ipv6:" + rules[i].ACL
		}
		if b, ok := binds[aclKey]; ok {
			rules[i].Interface = b.iface
			rules[i].Direction = b.dir
		}
	}
	return rules
}

func parseFWLine(acl string, ipv6 bool, prio int, raw string, f []string) FWRule {
	r := FWRule{
		ACL:      acl,
		IPv6:     ipv6,
		Priority: prio,
		Enabled:  true,
		Action:   f[0],
		Proto:    f[1],
		RawLine:  raw,
	}
	// Разбираем src, dst, порты, description, schedule, disabled.
	i := 2
	var addr string
	addr, i = consumeAddr(f, i)
	r.Src = addr
	if i < len(f) && isPortOp(f[i]) {
		r.SrcPort, i = consumePort(f, i)
	}
	if i < len(f) {
		addr, i = consumeAddr(f, i)
		r.Dst = addr
	}
	if i < len(f) && isPortOp(f[i]) {
		r.DstPort, i = consumePort(f, i)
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
	return r
}

func consumeAddr(f []string, i int) (string, int) {
	if i >= len(f) {
		return "any", i
	}
	switch f[i] {
	case "any":
		return "any", i + 1
	case "host":
		if i+1 < len(f) {
			return f[i+1], i + 2
		}
	}
	if i+1 < len(f) && !isPortOp(f[i+1]) && f[i+1] != "any" && f[i+1] != "host" &&
		f[i+1] != "description" && f[i+1] != "schedule" && f[i+1] != "disabled" &&
		strings.Count(f[i+1], ".") == 3 {
		return f[i] + "/" + f[i+1], i + 2
	}
	return f[i], i + 1
}

func isPortOp(s string) bool {
	return s == "eq" || s == "range" || s == "gt" || s == "lt" || s == "neq"
}

func consumePort(f []string, i int) (string, int) {
	op := f[i]
	if op == "range" && i+2 < len(f) {
		return f[i+1] + "-" + f[i+2], i + 3
	}
	if i+1 < len(f) {
		if op == "eq" {
			return f[i+1], i + 2
		}
		return op + " " + f[i+1], i + 2
	}
	return op, i + 1
}

// AddFWRuleCmds строит команды ndmc для добавления правила межсетевого экрана.
func AddFWRuleCmds(r FWRule) ([]string, error) {
	acl := sanitizeToken(r.ACL)
	if acl == "" {
		return nil, errors.New("не указано имя access-list")
	}
	act := strings.ToLower(strings.TrimSpace(r.Action))
	if act != "permit" && act != "deny" {
		return nil, errors.New("действие должно быть permit или deny")
	}
	proto := sanitizeToken(r.Proto)
	if proto == "" {
		proto = "ip"
		if r.IPv6 {
			proto = "ipv6"
		}
	}
	src := strings.TrimSpace(r.Src)
	if src == "" {
		src = "any"
	}
	dst := strings.TrimSpace(r.Dst)
	if dst == "" {
		dst = "any"
	}
	line := fmt.Sprintf("%s %s %s", act, proto, src)
	if r.SrcPort != "" {
		line += " " + formatPortClause(r.SrcPort)
	}
	line += " " + dst
	if r.DstPort != "" {
		line += " " + formatPortClause(r.DstPort)
	}
	if r.Schedule != "" {
		line += " schedule " + sanitizeToken(r.Schedule)
	}
	if d := sanitizeDesc(r.Description); d != "" {
		line += ` description "` + d + `"`
	}
	hdr := "access-list " + acl
	if r.IPv6 {
		hdr = "ipv6 access-list " + acl
	}
	return []string{hdr, line, "exit", "system configuration save"}, nil
}

// DelFWRuleCmds удаляет правило по его RawLine.
func DelFWRuleCmds(r FWRule) ([]string, error) {
	if r.ACL == "" || strings.TrimSpace(r.RawLine) == "" {
		return nil, errors.New("недостаточно данных для удаления правила")
	}
	hdr := "access-list " + sanitizeToken(r.ACL)
	if r.IPv6 {
		hdr = "ipv6 access-list " + sanitizeToken(r.ACL)
	}
	return []string{hdr, "no " + strings.TrimSpace(r.RawLine), "exit", "system configuration save"}, nil
}

func formatPortClause(p string) string {
	p = strings.TrimSpace(p)
	if a, b, ok := strings.Cut(p, "-"); ok {
		return "range " + sanitizeToken(a) + " " + sanitizeToken(b)
	}
	return "eq " + sanitizeToken(p)
}
