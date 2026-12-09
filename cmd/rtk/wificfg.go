package main

import (
	"regexp"
	"strings"
)

// wifiCreds — SSID и пароль точки доступа из `show running-config`.
type wifiCreds struct{ SSID, Pass string }

var (
	ifaceLineRe = regexp.MustCompile(`^interface\s+(\S+)\s*$`)
	psKeyRe     = regexp.MustCompile(`^authentication\s+wpa-psk\s+(?:ns3\s+|ns2\s+)?(\S+)\s*$`)
	ssidRe      = regexp.MustCompile(`^ssid\s+(.+?)\s*$`)
)

// parseWifiConfig разбирает текст running-config (формат — по документации Keenetic CLI и примерам
// конфигураций; на KeenOS 5.1.10 не проверялось, в том числе — отдаёт ли прошивка пароль открытым текстом).
func parseWifiConfig(text string) map[string]wifiCreds {
	out := map[string]wifiCreds{}
	cur := ""
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || l == "!" {
			if l == "!" {
				cur = ""
			}
			continue
		}
		if m := ifaceLineRe.FindStringSubmatch(l); m != nil && !strings.HasPrefix(raw, " ") {
			cur = m[1]
			continue
		}
		if cur == "" {
			continue
		}
		c := out[cur]
		if m := ssidRe.FindStringSubmatch(l); m != nil {
			c.SSID = strings.Trim(m[1], `"`)
		} else if m := psKeyRe.FindStringSubmatch(l); m != nil {
			c.Pass = m[1]
		} else {
			continue
		}
		out[cur] = c
	}
	return out
}
