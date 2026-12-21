//go:build !no_router

package main

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/netrules"
	"github.com/nightyshell/router-toolkit/internal/rlog"
)

type netrulesMod struct{}

func init() { core.Register(netrulesMod{}) }

func (netrulesMod) Name() string                           { return "netrules" }
func (netrulesMod) Start(context.Context, *core.Env) error { return nil }

func (netrulesMod) Commands() []core.Command {
	return []core.Command{
		// 1. Интернет-фильтры (Профили DNS)
		{Name: "dns", Label: "Профили и серверы DNS", Help: "профили DNS и серверы (IPv4 / IPv6 / DoT / DoH)", TG: true, Menu: menu.Filters, Run: cmdNRDNS},
		{Name: "dns_add", Label: "Добавить DNS-сервер", Help: "добавить DNS: <ipv4|ipv6|dot|doh> <ip|url> [sni=..] [spki=..] [domain=..] [iface=..] [profile=..]", TG: true, Admin: true, Menu: menu.Filters,
			Input: &core.Input{Prompt: "Введите: <ipv4|ipv6|dot|doh> <IP или https://URL> [sni=домен] [spki=подпись] [domain=фильтр] [iface=интерфейс]"}, Run: cmdNRDNSAdd},
		{Name: "dns_del", Label: "Удалить DNS-сервер", Help: "удалить DNS-сервер из конфигурации", TG: true, Admin: true, Menu: menu.Filters, Run: cmdNRDNSDel},

		// 2. Межсетевой экран (IPv4 / IPv6)
		{Name: "fw", Label: "Правила IPv4 / IPv6", Help: "правила межсетевого экрана по интерфейсам", TG: true, Menu: menu.Firewall, Run: cmdNRFW},
		{Name: "fw_add", Label: "Добавить правило МЭ", Help: "добавить правило: <acl> <permit|deny> <proto> <src> <dst> [dport=..] [v6] [desc=..]", TG: true, Admin: true, Menu: menu.Firewall,
			Input: &core.Input{Prompt: "Введите: <ACL> <permit|deny> <tcp|udp|ip|ipv6> <src> <dst> [dport=80] [v6] [desc=текст]"}, Run: cmdNRFWAdd},
		{Name: "fw_del", Label: "Удалить правило МЭ", Help: "удалить правило межсетевого экрана", TG: true, Admin: true, Menu: menu.Firewall, Run: cmdNRFWDel},

		// 3. Переадресация портов (IPv4 / IPv6 + UPnP)
		{Name: "pf", Label: "Правила проброса", Help: "правила переадресации портов IPv4/IPv6 и UPnP", TG: true, Menu: menu.PortFwd, Run: cmdNRPF},
		{Name: "pf_add", Label: "Добавить проброс", Help: "добавить проброс: <iface> <tcp|udp|tcpudp> <порт|от-до> <ip-цели> [порт-цели] [v6] [desc=..]", TG: true, Admin: true, Menu: menu.PortFwd,
			Input: &core.Input{Prompt: "Введите: <интерфейс> <tcp|udp|tcpudp> <порт|8000-8010> <IP или this> [порт-назначения] [v6]"}, Run: cmdNRPFAdd},
		{Name: "pf_del", Label: "Удалить проброс", Help: "удалить правило переадресации портов", TG: true, Admin: true, Menu: menu.PortFwd, Run: cmdNRPFDel},

		// 4. Маршрутизация (IPv4 / IPv6 + Маршруты DNS)
		{Name: "routes", Label: "Статические IPv4 / IPv6", Help: "статические маршруты IPv4/IPv6 и активная таблица IPv6", TG: true, Menu: menu.Routing, Run: cmdNRRoutes},
		{Name: "dns_lists", Label: "Списки доменов (DNS)", Help: "списки object-group fqdn: домены, IPv4, IPv6", TG: true, Menu: menu.Routing, Run: cmdNRDNSLists},
		{Name: "dns_list_ed", Label: "Правка списка доменов", Help: "добавить/удалить запись: <add|del> <имя-списка> <домен|IP|CIDR>", TG: true, Admin: true, Menu: menu.Routing,
			Input: &core.Input{Prompt: "Введите: <add|del> <имя-списка> <домен или IP/CIDR>"}, Run: cmdNRDNSListEdit},
		{Name: "dns_routes", Label: "Маршруты DNS", Help: "правила маршрутизации по спискам доменов", TG: true, Menu: menu.Routing, Run: cmdNRDNSRoutes},
		{Name: "dns_rt_add", Label: "Добавить маршрут DNS", Help: "добавить маршрут DNS: <список> <интерфейс> [gw=IP] [auto] [exclusive]", TG: true, Admin: true, Menu: menu.Routing,
			Input: &core.Input{Prompt: "Введите: <имя-списка> <интерфейс> [gw=IP] [auto] [exclusive]"}, Run: cmdNRDNSRouteAdd},
		{Name: "dns_rt_del", Label: "Удалить маршрут DNS", Help: "удалить правило маршрута DNS", TG: true, Admin: true, Menu: menu.Routing, Run: cmdNRDNSRouteDel},

		// 5. Доменное имя и доступ (DDNS; «Удалённый доступ» — подраздел). Белый/серый IP — строкой в тексте
		// раздела (Hooks.IPStatus), отдельной кнопки нет; команда осталась для CLI.
		{Name: "ip", Label: "Белый / серый IP", Help: "проверка WAN IP (публичный или CGNAT/NAT) и внешнего IP", TG: false, Menu: menu.Domain, Run: cmdNRDomainIP},
		{Name: "ddns", Label: "DDNS-сервисы", Help: "настроенные профили DDNS (без паролей); в боте — экран управления «🌐 DDNS-сервисы»", TG: false, Menu: menu.Domain, Run: cmdNRDDNS},

		// 6. Контроль доступа Wi-Fi
		{Name: "wifi_acl", Label: "Списки доступа Wi-Fi", Help: "режим (белый/чёрный список) и MAC по сегментам", TG: true, Menu: menu.WifiACL, Run: cmdNRWifiACL},
		{Name: "wifi_mode", Label: "Режим доступа Wi-Fi", Help: "переключить режим контроля доступа (none / white / black)", TG: true, Admin: true, Menu: menu.WifiACL, Run: cmdNRWifiMode},
		{Name: "wifi_mac", Label: "Правка MAC доступа", Help: "добавить или удалить MAC: <add|del> <интерфейс> <MAC>", TG: true, Admin: true, Menu: menu.WifiACL,
			Input: &core.Input{Prompt: "Введите: <add|del> <интерфейс, напр. WifiMaster0/AccessPoint0> <MAC>"}, Run: cmdNRWifiMAC},
	}
}

func runConfig(ctx context.Context) (string, error) {
	return keenetic.Ndmc(ctx, "show running-config")
}

func applyNdmc(ctx context.Context, env *core.Env, label string, cmds []string) error {
	rlog.PersistEvent("netrules %s (%d команд)", label, len(cmds))
	out, err := keenetic.NdmcSession(ctx, cmds)
	if err != nil {
		return fmt.Errorf("ndmc (%s): %v — %s", label, err, out)
	}
	fmt.Fprintf(env.Out, "✅ Применено (%s) и сохранено.\n", label)
	return nil
}

// --- 1. Интернет-фильтры ---

func cmdNRDNS(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	profs := netrules.ParseDNSProfiles(cfg)
	fmt.Fprintln(env.Out, "🔍 Интернет-фильтры (профили DNS):")
	for _, p := range profs {
		tr := "выкл"
		if p.Transit {
			tr = "вкл"
		}
		fmt.Fprintf(env.Out, "\n• Профиль «%s» (транзитные запросы: %s) — серверов: %d\n", p.Name, tr, len(p.Servers))
		for _, s := range p.Servers {
			ifc := s.Interface
			if ifc == "" {
				ifc = "Любой интерфейс"
			}
			line := fmt.Sprintf("  - [%s] %s (%s)", s.Type.Label(), s.Address, ifc)
			if s.TLSDomain != "" {
				line += " · TLS: " + s.TLSDomain
			}
			if s.SPKI != "" {
				line += " · SPKI задан"
			}
			if s.Domain != "" {
				line += " · домен: " + s.Domain
			}
			fmt.Fprintln(env.Out, line)
		}
	}
	return nil
}

func cmdNRDNSAdd(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 2 {
		return fmt.Errorf("формат: <ipv4|ipv6|dot|doh> <IP|URL> [sni=..] [spki=..] [domain=..] [iface=..] [profile=..]")
	}
	srv := netrules.DNSServer{Type: netrules.DNSServerType(strings.ToLower(a[0])), Address: a[1]}
	prof := "Системный"
	for _, tok := range a[2:] {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "sni", "tls":
			srv.TLSDomain = v
		case "spki":
			srv.SPKI = v
		case "domain":
			srv.Domain = v
		case "iface", "interface":
			srv.Interface = v
		case "profile":
			prof = v
		}
	}
	cmds, err := netrules.AddDNSServerCmds(prof, srv)
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "dns_add", cmds)
}

func cmdNRDNSDel(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	type item struct {
		prof string
		srv  netrules.DNSServer
	}
	var items []item
	var ch []core.Choice
	for _, p := range netrules.ParseDNSProfiles(cfg) {
		for _, s := range p.Servers {
			id := fmt.Sprintf("%d", len(items))
			items = append(items, item{p.Name, s})
			ch = append(ch, core.Choice{ID: id, Label: fmt.Sprintf("[%s] %s (%s)", s.Type, s.Address, p.Name)})
		}
	}
	if len(ch) == 0 {
		fmt.Fprintln(env.Out, "Пользовательских DNS-серверов не найдено.")
		return nil
	}
	pick, err := env.UI.Choose(ctx, "Выберите DNS-сервер для удаления:", ch)
	if err != nil {
		return err
	}
	idx := parseIntOr(pick, -1)
	if idx < 0 || idx >= len(items) {
		return core.ErrCancelled
	}
	cmds, err := netrules.DelDNSServerCmds(items[idx].prof, items[idx].srv)
	if err != nil {
		return err
	}
	ok, err := env.UI.Confirm(ctx, "Удалить DNS-сервер "+items[idx].srv.Address+"?", items[idx].srv.Address)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return applyNdmc(ctx, env, "dns_del", cmds)
}

// --- 2. Межсетевой экран ---

func cmdNRFW(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	rules := netrules.ParseFirewall(cfg)
	if len(rules) == 0 {
		fmt.Fprintln(env.Out, "🧱 Правил межсетевого экрана (access-list) не настроено.")
		return nil
	}
	fmt.Fprintf(env.Out, "🧱 Межсетевой экран (правил: %d):\n", len(rules))
	lastGrp := ""
	for _, r := range rules {
		grp := r.ACL
		if r.Interface != "" {
			grp = fmt.Sprintf("%s (%s, %s)", r.Interface, r.Direction, r.ACL)
		}
		if r.IPv6 {
			grp += " [IPv6]"
		}
		if grp != lastGrp {
			fmt.Fprintf(env.Out, "\n• %s:\n", grp)
			lastGrp = grp
		}
		st := "✅"
		if !r.Enabled {
			st = "⏸"
		}
		act := "Разрешить"
		if r.Action == "deny" {
			act = "Запретить"
		}
		src, dst := r.Src, r.Dst
		if r.SrcPort != "" {
			src += ":" + r.SrcPort
		}
		if r.DstPort != "" {
			dst += ":" + r.DstPort
		}
		line := fmt.Sprintf("  %s #%d %s %s %s → %s", st, r.Priority, act, r.Proto, src, dst)
		if r.Schedule != "" {
			line += " · расп: " + r.Schedule
		}
		if r.Description != "" {
			line += " · " + r.Description
		}
		fmt.Fprintln(env.Out, line)
	}
	return nil
}

func cmdNRFWAdd(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 5 {
		return fmt.Errorf("формат: <ACL> <permit|deny> <proto> <src> <dst> [sport=..] [dport=..] [v6] [schedule=..] [desc=..]")
	}
	r := netrules.FWRule{ACL: a[0], Action: a[1], Proto: a[2], Src: a[3], Dst: a[4]}
	for _, tok := range a[5:] {
		if tok == "v6" || tok == "ipv6" {
			r.IPv6 = true
			continue
		}
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(k) {
		case "sport":
			r.SrcPort = v
		case "dport":
			r.DstPort = v
		case "schedule":
			r.Schedule = v
		case "desc":
			r.Description = v
		}
	}
	cmds, err := netrules.AddFWRuleCmds(r)
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "fw_add", cmds)
}

func cmdNRFWDel(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	rules := netrules.ParseFirewall(cfg)
	if len(rules) == 0 {
		fmt.Fprintln(env.Out, "Правил межсетевого экрана нет.")
		return nil
	}
	var ch []core.Choice
	for i, r := range rules {
		lbl := fmt.Sprintf("#%d %s %s %s→%s", r.Priority, r.Action, r.Proto, r.Src, r.Dst)
		if r.Description != "" {
			lbl = r.Description
		}
		ch = append(ch, core.Choice{ID: fmt.Sprintf("%d", i), Label: lbl})
	}
	pick, err := env.UI.Choose(ctx, "Выберите правило МЭ для удаления:", ch)
	if err != nil {
		return err
	}
	idx := parseIntOr(pick, -1)
	if idx < 0 || idx >= len(rules) {
		return core.ErrCancelled
	}
	cmds, err := netrules.DelFWRuleCmds(rules[idx])
	if err != nil {
		return err
	}
	ok, err := env.UI.Confirm(ctx, "Удалить правило:\n"+rules[idx].RawLine, rules[idx].ACL)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return applyNdmc(ctx, env, "fw_del", cmds)
}

// --- 3. Переадресация портов (+ UPnP) ---

func cmdNRPF(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	rules := netrules.ParsePortFwd(cfg)
	fmt.Fprintf(env.Out, "🔀 Переадресация портов (правил: %d):\n", len(rules))
	for _, r := range rules {
		st := "✅"
		if !r.Enabled {
			st = "⏸"
		}
		ver := "IPv4"
		if r.IPv6 {
			ver = "IPv6"
		}
		to := r.ToPort
		if to == "" {
			to = r.OpenPort
		}
		tgt := r.Target
		if tgt == "this" {
			tgt = "сам Keenetic"
		}
		line := fmt.Sprintf("• %s [%s %s] %s :%s → %s:%s", st, ver, r.Proto, r.InIface, r.OpenPort, tgt, to)
		if r.Schedule != "" {
			line += " · расп: " + r.Schedule
		}
		if r.Description != "" {
			line += " · " + r.Description
		}
		fmt.Fprintln(env.Out, line)
	}
	rawUPnP, _ := keenetic.New().Raw("show/upnp/redirect")
	upnp := netrules.ParseUPnP(rawUPnP)
	fmt.Fprintf(env.Out, "\n🔌 Открытые порты по UPnP (%d):\n", len(upnp))
	for _, u := range upnp {
		fmt.Fprintf(env.Out, "• %s :%d → %s:%d %s\n", u.Proto, u.ExtPort, u.IntIP, u.IntPort, u.Desc)
	}
	return nil
}

func cmdNRPFAdd(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 4 {
		return fmt.Errorf("формат: <интерфейс> <tcp|udp|tcpudp> <порт|от-до> <IP|this> [порт-цели] [v6] [desc=..]")
	}
	r := netrules.PortFwdRule{InIface: a[0], Proto: a[1], OpenPort: a[2], Target: a[3]}
	for _, tok := range a[4:] {
		if tok == "v6" || tok == "ipv6" {
			r.IPv6 = true
		} else if k, v, ok := strings.Cut(tok, "="); ok {
			if k == "desc" {
				r.Description = v
			} else if k == "schedule" {
				r.Schedule = v
			}
		} else if r.ToPort == "" {
			r.ToPort = tok
		}
	}
	cmds, err := netrules.AddPortFwdCmds(r)
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "pf_add", cmds)
}

func cmdNRPFDel(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	rules := netrules.ParsePortFwd(cfg)
	if len(rules) == 0 {
		fmt.Fprintln(env.Out, "Правил переадресации портов нет.")
		return nil
	}
	var ch []core.Choice
	for i, r := range rules {
		lbl := fmt.Sprintf("%s %s:%s→%s", r.Proto, r.InIface, r.OpenPort, r.Target)
		if r.Description != "" {
			lbl = r.Description + " (:" + r.OpenPort + ")"
		}
		ch = append(ch, core.Choice{ID: fmt.Sprintf("%d", i), Label: lbl})
	}
	pick, err := env.UI.Choose(ctx, "Выберите правило проброса для удаления:", ch)
	if err != nil {
		return err
	}
	idx := parseIntOr(pick, -1)
	if idx < 0 || idx >= len(rules) {
		return core.ErrCancelled
	}
	cmds, err := netrules.DelPortFwdCmds(rules[idx])
	if err != nil {
		return err
	}
	ok, err := env.UI.Confirm(ctx, "Удалить проброс:\n"+rules[idx].RawLine, rules[idx].OpenPort)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return applyNdmc(ctx, env, "pf_del", cmds)
}

// --- 4. Маршрутизация (+ Маршруты DNS) ---

func cmdNRRoutes(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	routes, _, _ := netrules.ParseRouting(cfg)
	fmt.Fprintf(env.Out, "🗺 Статические маршруты в конфигурации (%d):\n", len(routes))
	for _, r := range routes {
		ver := "IPv4"
		if r.IPv6 {
			ver = "IPv6"
		}
		fmt.Fprintf(env.Out, "• [%s] %s → %s %s\n", ver, r.Dest, r.Gateway, r.Interface)
	}
	if raw6, err := keenetic.New().Raw("show/ipv6/route"); err == nil {
		if r6 := netrules.ParseIPv6Routes(raw6); len(r6) > 0 {
			fmt.Fprintf(env.Out, "\nАктивная таблица IPv6 (%d):\n", len(r6))
			for _, x := range r6 {
				fmt.Fprintf(env.Out, "• %s → %s (%s, metric %d)\n", x.Destination, x.Gateway, x.Interface, x.Metric)
			}
		}
	}
	return nil
}

func cmdNRDNSLists(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	_, lists, _ := netrules.ParseRouting(cfg)
	if len(lists) == 0 {
		fmt.Fprintln(env.Out, "Списков доменов (object-group fqdn) не найдено.")
		return nil
	}
	var ch []core.Choice
	for i, l := range lists {
		ch = append(ch, core.Choice{
			ID:    fmt.Sprintf("%d", i),
			Label: fmt.Sprintf("%s (дом:%d v4:%d v6:%d)", l.Name, l.DomainCount, l.IPv4Count, l.IPv6Count),
		})
	}
	pick, err := env.UI.Choose(ctx, fmt.Sprintf("📋 Списки доменов (%d шт.). Выберите список для просмотра:", len(lists)), ch)
	if err != nil {
		return err
	}
	idx := parseIntOr(pick, -1)
	if idx < 0 || idx >= len(lists) {
		return nil
	}
	dl := lists[idx]
	fmt.Fprintf(env.Out, "📋 Список «%s» (доменов: %d, IPv4: %d, IPv6: %d):\n", dl.Name, dl.DomainCount, dl.IPv4Count, dl.IPv6Count)
	for _, e := range dl.Entries {
		fmt.Fprintln(env.Out, "• "+e)
	}
	return nil
}

func cmdNRDNSListEdit(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 3 {
		return fmt.Errorf("формат: <add|del> <имя-списка> <домен|IP|CIDR>")
	}
	var cmds []string
	var err error
	switch strings.ToLower(a[0]) {
	case "add":
		cmds, err = netrules.AddDomainEntryCmds(a[1], a[2])
	case "del":
		cmds, err = netrules.DelDomainEntryCmds(a[1], a[2])
	default:
		return fmt.Errorf("первый аргумент должен быть add или del")
	}
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "dns_list_"+a[0], cmds)
}

func cmdNRDNSRoutes(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	_, _, dnsR := netrules.ParseRouting(cfg)
	if len(dnsR) == 0 {
		fmt.Fprintln(env.Out, "Маршрутов DNS (dns-proxy route) не настроено.")
		return nil
	}
	fmt.Fprintf(env.Out, "🧭 Маршруты DNS (%d):\n", len(dnsR))
	for _, r := range dnsR {
		st := "✅"
		if !r.Enabled {
			st = "⏸"
		}
		var flags []string
		if r.Auto {
			flags = append(flags, "авто")
		}
		if r.Exclusive {
			flags = append(flags, "эксклюзивный")
		}
		fl := ""
		if len(flags) > 0 {
			fl = " [" + strings.Join(flags, ", ") + "]"
		}
		fmt.Fprintf(env.Out, "• %s %s → %s %s%s\n", st, r.ListName, r.Interface, r.Gateway, fl)
	}
	return nil
}

func cmdNRDNSRouteAdd(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 2 {
		return fmt.Errorf("формат: <имя-списка> <интерфейс> [gw=IP] [auto] [exclusive]")
	}
	r := netrules.DNSRoute{ListName: a[0], Interface: a[1]}
	for _, tok := range a[2:] {
		switch tok {
		case "auto":
			r.Auto = true
		case "exclusive":
			r.Exclusive = true
		default:
			if v, ok := strings.CutPrefix(tok, "gw="); ok {
				r.Gateway = v
			}
		}
	}
	cmds, err := netrules.AddDNSRouteCmds(r)
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "dns_rt_add", cmds)
}

func cmdNRDNSRouteDel(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	_, _, dnsR := netrules.ParseRouting(cfg)
	if len(dnsR) == 0 {
		fmt.Fprintln(env.Out, "Маршрутов DNS нет.")
		return nil
	}
	var ch []core.Choice
	for i, r := range dnsR {
		ch = append(ch, core.Choice{ID: fmt.Sprintf("%d", i), Label: r.ListName + " → " + r.Interface})
	}
	pick, err := env.UI.Choose(ctx, "Выберите маршрут DNS для удаления:", ch)
	if err != nil {
		return err
	}
	idx := parseIntOr(pick, -1)
	if idx < 0 || idx >= len(dnsR) {
		return core.ErrCancelled
	}
	cmds, err := netrules.DelDNSRouteCmds(dnsR[idx])
	if err != nil {
		return err
	}
	ok, err := env.UI.Confirm(ctx, "Удалить маршрут DNS:\n"+dnsR[idx].RawLine, dnsR[idx].ListName)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return applyNdmc(ctx, env, "dns_rt_del", cmds)
}

// --- 5. Доменное имя и доступ (Белый / серый IP + DDNS) ---

func cmdNRDomainIP(ctx context.Context, env *core.Env, _ []string) error {
	var wan netip.Addr
	if a, _ := detectWANAddr(ctx, env); a != "" {
		wan, _ = netip.ParseAddr(a)
	}
	r, err := ipcheck.Check(ctx, wan, env.Cfg.List("ip.services", ipcheck.DefaultServices))
	if err != nil {
		return err
	}
	verdict := "🟠 Серый (CGNAT / за NAT)"
	if r.White {
		verdict = "🟢 Белый (публичный)"
	}
	ext := "не получен"
	if r.External.IsValid() {
		ext = r.External.String()
	}
	fmt.Fprintf(env.Out, "🌍 IP-адрес роутера: %s\n", verdict)
	fmt.Fprintf(env.Out, "• WAN IP: %s\n• Внешний IP: %s\n• Пояснение: %s\n", r.WAN, ext, r.Reason)
	if len(r.IPv6) > 0 {
		fmt.Fprintf(env.Out, "• Глобальный IPv6: %v\n", r.IPv6)
	}
	return nil
}

func cmdNRDDNS(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	rawDDNS, _ := keenetic.New().Raw("show/dyndns")
	list := netrules.MergeDDNSStatus(netrules.ParseDDNS(cfg), rawDDNS)
	if len(list) == 0 {
		fmt.Fprintln(env.Out, "🌐 Профили DDNS не настроены.")
		return nil
	}
	fmt.Fprintf(env.Out, "🌐 Настроенные профили DDNS (%d):\n", len(list))
	for _, d := range list {
		st := "✅ вкл"
		if !d.Enabled {
			st = "⏸ выкл"
		}
		prov := d.Provider
		if prov == "" && d.CustomURL != "" {
			prov = d.CustomURL
		}
		auto := "нет"
		if d.AutoDetect {
			auto = "да"
		}
		stat := ""
		if d.Status != "" {
			stat = " · статус: " + d.Status
		}
		fmt.Fprintf(env.Out, "• %s (%s%s): %s · провайдер: %s · логин: %s · автоопр. IP: %s · интерфейсы: %v\n",
			d.Name, st, stat, d.Domain, prov, d.Username, auto, d.Interfaces)
	}
	return nil
}

// --- 6. Контроль доступа Wi-Fi ---

func cmdNRWifiACL(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	segs := netrules.ParseWifiACL(cfg)
	if len(segs) == 0 {
		fmt.Fprintln(env.Out, "📶 Сегменты Wi-Fi (AccessPoint) в конфигурации не найдены.")
		return nil
	}
	fmt.Fprintln(env.Out, "📶 Контроль доступа Wi-Fi:")
	for _, s := range segs {
		fmt.Fprintf(env.Out, "\n• %s (%s) — режим: %s · MAC: %d\n", s.Segment, s.Interface, s.Mode.Label(), len(s.Entries))
		for _, e := range s.Entries {
			if e.Name != "" {
				fmt.Fprintf(env.Out, "  - %s (%s)\n", e.Name, e.MAC)
			} else {
				fmt.Fprintf(env.Out, "  - %s\n", e.MAC)
			}
		}
	}
	return nil
}

func cmdNRWifiMode(ctx context.Context, env *core.Env, _ []string) error {
	cfg, err := runConfig(ctx)
	if err != nil {
		return err
	}
	segs := netrules.ParseWifiACL(cfg)
	if len(segs) == 0 {
		fmt.Fprintln(env.Out, "Сегменты Wi-Fi не найдены.")
		return nil
	}
	var ch []core.Choice
	for _, s := range segs {
		ch = append(ch, core.Choice{ID: s.Interface, Label: fmt.Sprintf("%s (%s)", s.Segment, s.Mode.Label())})
	}
	ifc, err := env.UI.Choose(ctx, "Выберите сегмент Wi-Fi:", ch)
	if err != nil {
		return err
	}
	m, err := env.UI.Choose(ctx, "Выберите режим блокировки для "+ifc+":", []core.Choice{
		{ID: "none", Label: "Не использовать"},
		{ID: "white", Label: "Белый список"},
		{ID: "black", Label: "Чёрный список"},
	})
	if err != nil {
		return err
	}
	cmds, err := netrules.SetWifiACLModeCmds(ifc, netrules.WifiACLMode(m))
	if err != nil {
		return err
	}
	ok, err := env.UI.Confirm(ctx, "Переключить режим доступа Wi-Fi на "+m+"?", ifc)
	if err != nil || !ok {
		return core.ErrCancelled
	}
	return applyNdmc(ctx, env, "wifi_mode", cmds)
}

func cmdNRWifiMAC(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 3 {
		return fmt.Errorf("формат: <add|del> <интерфейс> <MAC>")
	}
	add := strings.ToLower(a[0]) == "add"
	if !add && strings.ToLower(a[0]) != "del" {
		return fmt.Errorf("первый аргумент должен быть add или del")
	}
	cmds, err := netrules.WifiACLMACCmds(a[1], a[2], add)
	if err != nil {
		return err
	}
	return applyNdmc(ctx, env, "wifi_mac_"+a[0], cmds)
}
