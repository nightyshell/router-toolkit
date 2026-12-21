package netrules

import (
	"encoding/json"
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
			// На KeeneticOS 5.1 пустая заглушка `dyndns profile _WEBADMIN` присутствует всегда — пропускаем её.
			emptyStub := cur.Name == "_WEBADMIN" && cur.Provider == "" && cur.Domain == "" && cur.CustomURL == "" && cur.Username == ""
			if !emptyStub {
				out = append(out, *cur)
			}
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

// DDNSTypes — типы сервисов `dyndns profile … type` (справочник команд KeeneticOS, 3.23.4).
var DDNSTypes = []string{"noip", "dyndns", "duckdns", "desec", "dnsomatic", "opendns", "anydns", "dnshome", "dyndnsfree", "custom"}

// DDNSNew — новый профиль. Пароль/токен уходит только в ndmc и нигде не сохраняется и не выводится.
type DDNSNew struct {
	Name, Type, Domain, Username, Password, URL string
}

func validDDNSType(t string) bool {
	for _, x := range DDNSTypes {
		if x == t {
			return true
		}
	}
	return false
}

// cliValue — значение для CLI: непустое, без пробелов и управляющих символов (иначе ndmc поймёт иначе).
func cliValue(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f || r == ';' || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// DDNSProfileName — имя профиля из домена: латиница, цифры, «-» и «_», не длиннее 32.
func DDNSProfileName(domain string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(domain) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == '.':
			b.WriteRune('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	n := strings.Trim(b.String(), "_-")
	if n == "" {
		n = "rtk"
	}
	return n
}

// AddDDNSCmds — создать профиль (dyndns profile: type, domain, username, password, url) и, если известен
// WAN-интерфейс, привязать к нему (interface … dyndns profile) — так профиль начинает работать. Затем сохранить.
func AddDDNSCmds(n DDNSNew, wanIface string) ([]string, error) {
	n.Name = sanitizeToken(n.Name)
	switch {
	case !cliValue(n.Name, 64) || n.Name == "_WEBADMIN":
		return nil, errors.New("некорректное имя профиля")
	case !validDDNSType(n.Type):
		return nil, errors.New("неизвестный тип сервиса DDNS")
	case !cliValue(n.Domain, 254) || !strings.Contains(n.Domain, "."):
		return nil, errors.New("укажите домен, например myhost.example.com")
	case n.Username != "" && !cliValue(n.Username, 64):
		return nil, errors.New("логин: до 64 символов, без пробелов")
	case !cliValue(n.Password, 64):
		return nil, errors.New("пароль/токен: до 64 символов, без пробелов")
	case n.Type == "custom" && (!cliValue(n.URL, 512) || !(strings.HasPrefix(n.URL, "http://") || strings.HasPrefix(n.URL, "https://"))):
		return nil, errors.New("для custom нужен URL обновления (http:// или https://)")
	case wanIface != "" && !cliValue(wanIface, 64):
		return nil, errors.New("некорректный интерфейс WAN")
	}
	cmds := []string{"dyndns profile " + n.Name, "type " + n.Type, "domain " + n.Domain}
	if n.Username != "" {
		cmds = append(cmds, "username "+n.Username)
	}
	cmds = append(cmds, "password "+n.Password)
	if n.Type == "custom" {
		cmds = append(cmds, "url "+n.URL)
	}
	cmds = append(cmds, "exit")
	if wanIface != "" {
		cmds = append(cmds, "interface "+wanIface, "dyndns profile "+n.Name, "exit")
	}
	return append(cmds, "system configuration save"), nil
}

// BindDDNSCmds — включить (привязать к интерфейсу) или выключить (отвязать) профиль: в KeeneticOS профиль
// работает, только когда назначен интерфейсу (interface … dyndns profile ‹имя›, справочник 3.29.59).
func BindDDNSCmds(profile, iface string, on bool) ([]string, error) {
	p, i := sanitizeToken(profile), sanitizeToken(iface)
	if !cliValue(p, 64) {
		return nil, errors.New("не указано имя профиля DDNS")
	}
	if !cliValue(i, 64) {
		return nil, errors.New("не определён интерфейс WAN для профиля DDNS")
	}
	act := "dyndns profile " + p
	if !on {
		act = "no dyndns profile"
	}
	return []string{"interface " + i, act, "exit", "system configuration save"}, nil
}

// UpdateDDNSCmds — обновить адрес сейчас (interface … dyndns update, справочник 3.29.60). Настройки не меняются.
func UpdateDDNSCmds(iface string, force bool) ([]string, error) {
	i := sanitizeToken(iface)
	if !cliValue(i, 64) {
		return nil, errors.New("профиль не привязан к интерфейсу — сначала включите его")
	}
	c := "dyndns update"
	if force {
		c += " force"
	}
	return []string{"interface " + i, c, "exit"}, nil
}

// DeleteDDNSCmds — отвязать профиль от интерфейсов и удалить (no dyndns profile ‹имя›), затем сохранить.
func DeleteDDNSCmds(profile string, ifaces []string) ([]string, error) {
	p := sanitizeToken(profile)
	if !cliValue(p, 64) || p == "_WEBADMIN" {
		return nil, errors.New("некорректное имя профиля DDNS")
	}
	var cmds []string
	for _, i := range ifaces {
		if i = sanitizeToken(i); cliValue(i, 64) {
			cmds = append(cmds, "interface "+i, "no dyndns profile", "exit")
		}
	}
	return append(cmds, "no dyndns profile "+p, "system configuration save"), nil
}

// ApplyDDNSBindings — к каким интерфейсам привязан профиль (строки `dyndns profile ‹имя›` в блоках interface);
// привязанный профиль — активный, непривязанный — выключен.
func ApplyDDNSBindings(list []DDNSConfig, cfg string) []DDNSConfig {
	bound := map[string][]string{}
	iface := ""
	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" {
			continue
		}
		f := strings.Fields(trim)
		if raw[0] != ' ' && raw[0] != '\t' {
			iface = ""
			if len(f) >= 2 && f[0] == "interface" {
				iface = f[1]
			}
			continue
		}
		if iface != "" && len(f) == 3 && f[0] == "dyndns" && f[1] == "profile" {
			bound[f[2]] = append(bound[f[2]], iface)
		}
	}
	for i := range list {
		list[i].Interfaces = bound[list[i].Name]
		list[i].Enabled = len(list[i].Interfaces) > 0
	}
	return list
}

// MergeDDNSStatus подмешивает живой статус из GET /rci/show/dyndns (секреты не читаются).
func MergeDDNSStatus(list []DDNSConfig, rciRaw []byte) []DDNSConfig {
	if len(rciRaw) == 0 {
		return list
	}
	var arr []struct {
		Profile string `json:"profile"`
		Type    string `json:"type"`
		Domain  string `json:"domain"`
		Status  string `json:"status"`
		Status6 string `json:"status6"`
	}
	if json.Unmarshal(rciRaw, &arr) != nil {
		return list
	}
	byName := map[string]int{}
	for i := range list {
		byName[list[i].Name] = i
	}
	for _, x := range arr {
		if idx, ok := byName[x.Profile]; ok {
			if x.Status != "" {
				list[idx].Status = x.Status
			}
			if list[idx].Domain == "" && x.Domain != "" {
				list[idx].Domain = x.Domain
			}
			if list[idx].Provider == "" && x.Type != "" {
				list[idx].Provider = x.Type
			}
		}
	}
	return list
}
