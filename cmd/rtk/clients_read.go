//go:build !no_tgbot

package main

// Чтение текущих настроек клиента (только GET /rci/…). Формы ответов нескольких узлов на KeeneticOS 5.1 не проверены
// (см. docs/BOT.md): разборщики терпимы, а если значение прочитать нельзя — бот показывает «не удалось прочитать».

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// namedOptions: объект {"id":{"description":"…"}} или массив [{"id"/"name":…}] → варианты выбора.
func namedOptions(raw []byte) []tgbot.PickOpt {
	var top any
	if json.Unmarshal(raw, &top) != nil {
		return nil
	}
	out := []tgbot.PickOpt{}
	switch t := top.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			m, _ := t[k].(map[string]any)
			title := k
			if m != nil {
				for _, f := range []string{"description", "title", "name"} {
					if s, ok := m[f].(string); ok && strings.TrimSpace(s) != "" {
						title = strings.TrimSpace(s)
						break
					}
				}
			}
			out = append(out, tgbot.PickOpt{ID: k, Title: title})
		}
	case []any:
		for _, e := range t {
			m, _ := e.(map[string]any)
			id, _ := m["id"].(string)
			if id == "" {
				id, _ = m["name"].(string)
			}
			if id == "" {
				continue
			}
			title := id
			if s, ok := m["description"].(string); ok && strings.TrimSpace(s) != "" {
				title = strings.TrimSpace(s)
			}
			out = append(out, tgbot.PickOpt{ID: id, Title: title})
		}
	default:
		return nil
	}
	return out
}

// mentionsMAC — есть ли mac в JSON (как значение или как ключ). ok=false — ответ не разобран.
func mentionsMAC(raw []byte, mac string) (found, ok bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	var walk func(any) bool
	walk = func(x any) bool {
		switch t := x.(type) {
		case string:
			return strings.EqualFold(t, mac)
		case map[string]any:
			for k, e := range t {
				if strings.EqualFold(k, mac) || walk(e) {
					return true
				}
			}
		case []any:
			for _, e := range t {
				if walk(e) {
					return true
				}
			}
		}
		return false
	}
	return walk(v), true
}

// bandOf — диапазон, заданный клиенту в ответе interface/<Bridge>/mac/band: 0 → 2,4 ГГц, 1 → 5 ГГц.
func bandOf(raw []byte, mac string) (band string, ok bool) {
	found, ok := mentionsMAC(raw, mac)
	if !ok {
		return "", false
	}
	if !found {
		return "both", true
	}
	var v any
	_ = json.Unmarshal(raw, &v)
	var walk func(any) string
	walk = func(x any) string {
		switch t := x.(type) {
		case map[string]any:
			for k, e := range t {
				if strings.EqualFold(k, mac) {
					return bandVal(e)
				}
			}
			var hit bool
			for _, e := range t {
				if s, isS := e.(string); isS && strings.EqualFold(s, mac) {
					hit = true
				}
			}
			if hit {
				return bandVal(firstOf(t, "band", "value"))
			}
			for _, e := range t {
				if r := walk(e); r != "" {
					return r
				}
			}
		case []any:
			for _, e := range t {
				if r := walk(e); r != "" {
					return r
				}
			}
		}
		return ""
	}
	if b := walk(v); b != "" {
		return b, true
	}
	return "", false
}

func firstOf(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func bandVal(v any) string {
	switch t := v.(type) {
	case float64:
		if t == 0 {
			return "2.4"
		}
		if t == 1 {
			return "5"
		}
	case string:
		switch strings.TrimSpace(t) {
		case "0", "2.4", "2,4":
			return "2.4"
		case "1", "5":
			return "5"
		}
	}
	return ""
}

// findDHCPHost — запись ip dhcp host с этим MAC: имя и IP.
func findDHCPHost(raw []byte, mac string) (name, ip string) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "", ""
	}
	check := func(key string, m map[string]any) bool {
		if s, _ := m["mac"].(string); !strings.EqualFold(s, mac) {
			return false
		}
		name, _ = m["name"].(string)
		if name == "" {
			name, _ = m["host"].(string)
		}
		if name == "" {
			name = key
		}
		ip, _ = m["ip"].(string)
		return true
	}
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if m, ok := e.(map[string]any); ok && check(k, m) {
				return
			}
		}
	case []any:
		for _, e := range t {
			if m, ok := e.(map[string]any); ok && check("", m) {
				return
			}
		}
	}
	return "", ""
}

// clientOpts — всё, что нужно экрану настроек клиента; недоступное остаётся неизвестным.
func clientOpts(ctx context.Context, mac string) (tgbot.ClientOpts, error) {
	mac = strings.ToLower(mac)
	var o tgbot.ClientOpts
	if !macRe.MatchString(mac) {
		return o, errBadMAC
	}
	ci, cur := clientEnv(mac)
	o.Policies, o.Schedules = readPolicies(), readSchedules()
	if o.Policies == nil {
		o.Notes = append(o.Notes, "список политик не прочитан")
	}
	if o.Schedules == nil {
		o.Notes = append(o.Notes, "список расписаний не прочитан")
	}
	if ci.Bridge != "" {
		if raw, err := rciRaw("interface/" + ci.Bridge + "/mac/band"); err == nil {
			o.Band, _ = bandOf(raw, mac)
		}
	}
	if o.Band == "" {
		o.Notes = append(o.Notes, "диапазон Wi-Fi не прочитан")
	}
	for _, m := range ci.Masters5 {
		if raw, err := rciRaw("interface/" + m + "/mac/vht40"); err == nil {
			if f, ok := mentionsMAC(raw, mac); ok {
				o.VHTKnown = true
				o.VHT = o.VHT || f
			}
		}
	}
	if raw, err := rciRaw("ip/dhcp/host"); err == nil {
		_, ip := findDHCPHost(raw, mac)
		o.StaticKnown, o.StaticIP = true, ip
		if ci.DHCPName == "" {
			o.StaticIP = ""
		}
	}
	if cur != nil {
		o.CurrentIP = cur.IP
		if raw, err := rciRaw("show/upnp/redirect"); err == nil {
			o.UPnP = render.ClientUPnP(raw, cur.IP)
			o.UPnPKnown = true
		}
	}
	return o, nil
}
