package netrules

import (
	"errors"
	"strings"
)

// DDNSConfig — настройка DDNS (НИКОГДА не хранит и не выводит пароли/токены).
type DDNSConfig struct {
	Name       string // имя профиля/сервиса
	Provider   string // noip, dyndns, custom, ...
	CustomURL  string // очищенный от пароля URL (если custom)
	Domain     string
	Username   string
	Status     string // из /rci/show/dyndns (если доступно)
	AutoDetect bool
	Interfaces []string
	Enabled    bool
}

// ParseDDNS извлекает профили DDNS из `show running-config`, строго отбрасывая пароли и токены.
func ParseDDNS(cfg string) []DDNSConfig {
	var out []DDNSConfig
	var cur *DDNSConfig
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || trim == "!" {
			if trim == "!" {
				flush()
			}
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		f := strings.Fields(trim)
		if !indented {
			flush()
			if len(f) >= 2 && (f[0] == "dyndns" || f[0] == "ddns") && f[1] == "profile" {
				name := "default"
				if len(f) >= 3 {
					name = f[2]
				}
				cur = &DDNSConfig{Name: name, Enabled: true}
			} else if len(f) >= 3 && f[0] == "service" && f[1] == "dyndns" {
				cur = &DDNSConfig{Name: f[2], Enabled: true}
			}
			continue
		}
		if cur == nil || len(f) == 0 {
			continue
		}
		switch f[0] {
		case "password", "secret", "token", "key":
			// Никогда не сохраняем и не выводим пароли/токены.
			continue
		case "no":
			if len(f) >= 2 && f[1] == "enable" {
				cur.Enabled = false
			}
		case "disable", "disabled":
			cur.Enabled = false
		case "service", "provider":
			if len(f) >= 2 {
				cur.Provider = f[1]
			}
		case "domain", "hostname":
			if len(f) >= 2 {
				cur.Domain = f[1]
			}
		case "username", "login":
			if len(f) >= 2 {
				cur.Username = f[1]
			}
		case "url":
			if len(f) >= 2 {
				cur.CustomURL = scrubURLCreds(f[1])
			}
		case "auto-detect", "ip-detect":
			cur.AutoDetect = true
		case "interface":
			if len(f) >= 2 {
				cur.Interfaces = append(cur.Interfaces, f[1])
			}
		}
	}
	flush()
	return out
}

func scrubURLCreds(u string) string {
	if i := strings.Index(u, "://"); i > 0 {
		rest := u[i+3:]
		if at := strings.IndexByte(rest, '@'); at > 0 {
			if slash := strings.IndexByte(rest, '/'); slash < 0 || at < slash {
				u = u[:i+3] + "***@" + rest[at+1:]
			}
		}
	}
	if q := strings.IndexByte(u, '?'); q > 0 {
		u = u[:q] + "?***"
	}
	return u
}

// ToggleDDNSCmds включает или выключает профиль DDNS через ndmc.
func ToggleDDNSCmds(profile string, enable bool) ([]string, error) {
	p := sanitizeToken(profile)
	if p == "" {
		return nil, errors.New("не указано имя профиля DDNS")
	}
	act := "enable"
	if !enable {
		act = "no enable"
	}
	return []string{"dyndns profile " + p, act, "exit", "system configuration save"}, nil
}
