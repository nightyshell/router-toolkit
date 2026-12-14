//go:build !no_tgbot

package main

// Управление клиентами «как в веб-интерфейсе KeeneticOS 5.1»: регистрация, политика доступа, диапазон Wi-Fi,
// VHT-совместимость, расписание, приоритет, ограничение скорости, постоянный IP, Wake-on-LAN.
//
// Изменения выполняются тем же способом, что и прежние «переименовать/заблокировать»: ndmc -c "<команда CLI>",
// затем `system configuration save`. Чтение (политики, расписания, текущие значения) — только GET /rci/....
//
// Команды (справочник команд Keenetic CLI 4.x/4.3 и примечания к выпуску KeeneticOS 3.5):
//   known host <имя> <mac> / no known host <mac>          — регистрация клиента            (справочник)
//   ip hotspot host <mac> permit|deny                      — доступ в интернет              (справочник)
//   ip hotspot host <mac> policy <политика> / no … policy  — политика доступа               (справочник)
//   ip hotspot host <mac> schedule <имя> / no … schedule   — расписание                     (справочник)
//   ip hotspot host <mac> priority <1-7> / no … priority   — приоритет трафика (6 — норма)  (справочник)
//   ip traffic-shape host <mac> rate <кбит/с> [asymmetric <кбит/с>] / no ip traffic-shape host <mac> (справочник)
//   ip dhcp host <имя> <mac> <ip> / no ip dhcp host <имя>  — постоянный IP                  (порядок аргументов — по синопсису)
//   ip hotspot wake <mac>                                  — Wake-on-LAN                    (справочник)
//   interface <Bridge> mac band <mac> 0|1 / interface <Bridge> no mac band <mac> — диапазон (0 — 2,4 ГГц, 1 — 5 ГГц; с 3.5)
//   interface <WifiMaster5ГГц> mac vht40 <mac> / interface … no mac vht40 <mac> — «Режим VHT-совместимости» (с 3.06)
// Не проверено на железе: ничего из перечисленного не выполнялось (доступа к роутеру нет); форма «interface X no …»
// в одну строку взята из практики ndmc на форумах Keenetic. Подробности и пометки — docs/BOT.md.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

var (
	ndmcRun   = keenetic.Ndmc // подменяется в тестах
	errBadMAC = errors.New("недопустимый MAC-адрес")
)

type clientCmd struct {
	Cmd      string
	Optional bool // ошибка не критична («no …» для того, чего не было)
}

type clientInfo struct {
	MAC      string
	Known    bool
	Name     string   // имя для регистрации по умолчанию
	Bridge   string   // Bridge0 …
	Masters5 []string // WifiMaster 5 ГГц
	DHCPName string   // имя записи ip dhcp host с этим MAC, если есть
	Policies []string // допустимые политики (nil — не проверять)
	Scheds   []string
}

var (
	nameArgRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,40}$`)
	bridgeRe  = regexp.MustCompile(`^Bridge\d+$`)
	masterRe  = regexp.MustCompile(`^WifiMaster\d+$`)
	failRe    = regexp.MustCompile(`(?i)(\berror\b|not found|argument parse|не найден|ошибк)`)
)

// ndmcFailed — роутер отклонил команду: ненулевой код или текст ошибки в ответе (формат ответов ndmc не проверен).
func ndmcFailed(out string, err error) bool { return err != nil || failRe.MatchString(out) }

func inList(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// parseRate разбирает ограничение: «5», «5 Мбит/с», «512 кбит», «10/2» (скачивание/отдача). По умолчанию — Мбит/с.
// Возвращает кбит/с; допустимо 64 … 1 000 000.
func parseRate(s string) (down, up int, err error) {
	one := func(p string) (int, error) {
		p = strings.TrimSpace(p)
		mult := 1000.0
		for _, suf := range []string{"кбит/с", "кбит", "kbit/s", "kbps", "kbit", "кб", "kb", "к", "k"} {
			if strings.HasSuffix(p, suf) {
				mult, p = 1, strings.TrimSpace(strings.TrimSuffix(p, suf))
				break
			}
		}
		for _, suf := range []string{"мбит/с", "мбит", "mbit/s", "mbps", "mbit", "мб", "mb", "м", "m"} {
			if strings.HasSuffix(p, suf) {
				p = strings.TrimSpace(strings.TrimSuffix(p, suf))
				break
			}
		}
		f, e := strconv.ParseFloat(strings.Replace(p, ",", ".", 1), 64)
		if e != nil || f <= 0 {
			return 0, errors.New("не понял число")
		}
		k := int(f*mult + 0.5)
		if k < 64 || k > 1_000_000 {
			return 0, errors.New("допустимо от 64 кбит/с до 1 Гбит/с")
		}
		return k, nil
	}
	s = strings.ToLower(strings.TrimSpace(s))
	a, b, two := strings.Cut(strings.ReplaceAll(s, "бит/с", "бит"), "/")
	a = strings.ReplaceAll(a, "bit/s", "bit")
	if down, err = one(a); err != nil {
		return 0, 0, err
	}
	if two && strings.TrimSpace(b) != "" {
		if up, err = one(b); err != nil {
			return 0, 0, err
		}
	}
	return down, up, nil
}

// clientCommands строит команды CLI для действия act. Чистая функция (тестируется без роутера).
func clientCommands(ci clientInfo, act, arg string) ([]clientCmd, error) {
	mac := ci.MAC
	if !macRe.MatchString(mac) {
		return nil, errBadMAC
	}
	hs := "ip hotspot host " + mac + " "
	var cmds []clientCmd
	add := func(c string, opt bool) { cmds = append(cmds, clientCmd{c, opt}) }
	needReg := true
	switch act {
	case "register":
		name := cleanHostName(arg)
		if name == "" {
			return nil, errors.New("пустое имя")
		}
		add("known host "+quoteArg(name)+" "+mac, false)
		needReg = false
	case "unregister":
		add("no known host "+mac, false)
		needReg = false
	case "wake":
		add("ip hotspot wake "+mac, false)
		needReg = false
	case "policy": // arg: "" (по умолчанию) | "deny" | имя политики
		switch arg {
		case "":
			add("no "+hs+"policy", true)
			add(hs+"permit", false)
		case "deny":
			add(hs+"deny", false)
		default:
			if !nameArgRe.MatchString(arg) || (ci.Policies != nil && !inList(ci.Policies, arg)) {
				return nil, errors.New("такой политики нет на роутере")
			}
			add(hs+"permit", false)
			add(hs+"policy "+arg, false)
		}
	case "schedule":
		if arg == "" {
			add("no "+hs+"schedule", true)
		} else {
			if !nameArgRe.MatchString(arg) || (ci.Scheds != nil && !inList(ci.Scheds, arg)) {
				return nil, errors.New("такого расписания нет на роутере")
			}
			add(hs+"schedule "+arg, false)
		}
	case "priority":
		p, err := strconv.Atoi(arg)
		if arg == "" {
			p, err = 6, nil
		}
		if err != nil || p < 1 || p > 7 {
			return nil, errors.New("приоритет: число от 1 до 7")
		}
		if p == 6 {
			add("no "+hs+"priority", true)
		} else {
			add(hs+"priority "+strconv.Itoa(p), false)
		}
	case "limit": // arg: "off" | "<вниз>[/<вверх>]" в кбит/с
		if arg == "off" || arg == "" {
			add("no ip traffic-shape host "+mac, true)
		} else {
			d, u, _ := strings.Cut(arg, "/")
			dn, e1 := strconv.Atoi(d)
			if e1 != nil || dn < 64 || dn > 1_000_000 {
				return nil, errors.New("скорость: от 64 кбит/с до 1 Гбит/с")
			}
			c := "ip traffic-shape host " + mac + " rate " + strconv.Itoa(dn)
			if u != "" {
				up, e2 := strconv.Atoi(u)
				if e2 != nil || up < 64 || up > 1_000_000 {
					return nil, errors.New("скорость отдачи: от 64 кбит/с до 1 Гбит/с")
				}
				c += " asymmetric " + strconv.Itoa(up)
			}
			add(c, false)
		}
	case "ip": // arg: "off" | IPv4
		needReg = false
		if arg == "off" || arg == "" {
			if ci.DHCPName == "" {
				return nil, errors.New("постоянного IP у этого клиента нет")
			}
			add("no ip dhcp host "+quoteArg(ci.DHCPName), false)
		} else {
			ip := net.ParseIP(arg)
			if ip == nil || ip.To4() == nil {
				return nil, errors.New("нужен адрес IPv4, например 192.168.1.50")
			}
			name := firstStr(ci.DHCPName, strings.ReplaceAll(cleanHostName(ci.Name), " ", "-"), "client-"+strings.ReplaceAll(mac[9:], ":", ""))
			add("ip dhcp host "+quoteArg(name)+" "+mac+" "+ip.To4().String(), false)
		}
	case "band": // arg: both | 2.4 | 5
		if !bridgeRe.MatchString(ci.Bridge) {
			return nil, errors.New("не удалось определить сегмент (Bridge) клиента")
		}
		switch arg {
		case "both":
			add("interface "+ci.Bridge+" no mac band "+mac, true)
		case "2.4":
			add("interface "+ci.Bridge+" mac band "+mac+" 0", false)
		case "5":
			add("interface "+ci.Bridge+" mac band "+mac+" 1", false)
		default:
			return nil, errors.New("диапазон: both, 2.4 или 5")
		}
	case "vht": // arg: on | off
		if len(ci.Masters5) == 0 {
			return nil, errors.New("на роутере не найден радиомодуль 5 ГГц")
		}
		for _, m := range ci.Masters5 {
			if !masterRe.MatchString(m) {
				continue
			}
			if arg == "on" {
				add("interface "+m+" mac vht40 "+mac, false)
			} else {
				add("interface "+m+" no mac vht40 "+mac, true)
			}
		}
	default:
		return nil, errors.New("неизвестное действие")
	}
	if needReg && !ci.Known {
		name := cleanHostName(ci.Name)
		if name == "" {
			name = mac
		}
		cmds = append([]clientCmd{{"known host " + quoteArg(name) + " " + mac, false}}, cmds...)
	}
	return cmds, nil
}

// runClientCmds выполняет команды; отказ роутера (код возврата или текст ошибки) — наружу с текстом ответа.
func runClientCmds(ctx context.Context, cmds []clientCmd) error {
	for _, c := range cmds {
		out, err := ndmcRun(ctx, c.Cmd)
		bad := ndmcFailed(out, err)
		log.Printf("клиент: ndmc %q → %s", c.Cmd, map[bool]string{true: "ОШИБКА", false: "ok"}[bad])
		if bad && !c.Optional {
			msg := strings.TrimSpace(out)
			if msg == "" && err != nil {
				msg = err.Error()
			}
			return fmt.Errorf("роутер отклонил команду «%s»: %s", c.Cmd, textTrunc(msg, 300))
		}
	}
	return nil
}

func textTrunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// clientEnv собирает данные о клиенте и роутере (только чтение).
func clientEnv(mac string) (clientInfo, *render.Client) {
	ci := clientInfo{MAC: mac}
	cl, _ := hotspotClients()
	var cur *render.Client
	for i := range cl {
		if cl[i].MAC == mac {
			cur = &cl[i]
		}
	}
	if cur != nil {
		ci.Known = cur.Known
		ci.Name = firstStr(cur.Hostname, cur.Name)
		ci.Bridge = cur.SegID
	}
	if raw, err := rciRaw("show/interface"); err == nil {
		for _, r := range render.ParseRadios(raw) {
			if strings.HasPrefix(r.Band, "5") {
				ci.Masters5 = append(ci.Masters5, r.ID)
			}
		}
	}
	sort.Strings(ci.Masters5)
	if raw, err := rciRaw("ip/dhcp/host"); err == nil {
		ci.DHCPName, _ = findDHCPHost(raw, mac)
	}
	return ci, cur
}

// clientSet — одно действие над клиентом (владелец проверен выше, в боте). Возвращает пояснение для пользователя.
func clientSet(ctx context.Context, mac, act, arg string) (string, error) {
	mac = strings.ToLower(mac)
	if !macRe.MatchString(mac) {
		return "", errBadMAC
	}
	ci, _ := clientEnv(mac)
	switch act {
	case "policy":
		if arg != "" && arg != "deny" {
			ci.Policies = optionIDs(readPolicies())
		}
	case "schedule":
		if arg != "" {
			ci.Scheds = optionIDs(readSchedules())
		}
	case "limit":
		if arg != "off" && arg != "" {
			d, u, err := parseRate(arg)
			if err != nil {
				return "", err
			}
			arg = strconv.Itoa(d)
			if u > 0 {
				arg += "/" + strconv.Itoa(u)
			}
		}
	}
	cmds, err := clientCommands(ci, act, arg)
	if err != nil {
		return "", err
	}
	log.Printf("клиент %s: действие %s %q (%d команд)", mac, act, arg, len(cmds))
	if err := runClientCmds(ctx, cmds); err != nil {
		return "", err
	}
	if act == "wake" {
		return "", nil // конфигурацию менять не нужно
	}
	note := ""
	if !ci.Known && act != "register" && act != "unregister" && act != "ip" {
		note = "Клиент автоматически зарегистрирован (команды роутера требуют регистрации)."
	}
	if err := saveConfig(ctx); err != nil {
		return note, err
	}
	return note, nil
}

func optionIDs(o []tgbot.PickOpt) []string {
	if o == nil {
		return nil
	}
	out := make([]string, 0, len(o))
	for _, x := range o {
		out = append(out, x.ID)
	}
	return out
}

// readPolicies — политики доступа роутера (GET /rci/ip/policy: {"Policy0":{"description":"…"}}).
func readPolicies() []tgbot.PickOpt {
	for _, p := range []string{"ip/policy", "show/ip/policy"} {
		if raw, err := rciRaw(p); err == nil {
			if o := namedOptions(raw); o != nil {
				return o
			}
		}
	}
	return nil
}

// readSchedules — расписания (GET /rci/schedule: {"имя":{…}}).
func readSchedules() []tgbot.PickOpt {
	for _, p := range []string{"schedule", "show/schedule"} {
		if raw, err := rciRaw(p); err == nil {
			if o := namedOptions(raw); o != nil {
				return o
			}
		}
	}
	return nil
}
