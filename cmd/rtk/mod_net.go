//go:build !no_net

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
)

type netMod struct{}

func init() { core.Register(netMod{}) }

func (netMod) Name() string                           { return "net" }
func (netMod) Start(context.Context, *core.Env) error { return nil }

func (netMod) Commands() []core.Command {
	return []core.Command{
		{Name: "ip", Label: "Белый или серый IP", Help: "белый или серый IP", TG: true, Menu: menu.Net, Run: cmdIP},
		{Name: "tg", Label: "Проверить Telegram", Help: "доступ к Telegram по всем маршрутам", TG: true, Menu: menu.Net, Run: cmdTG},
		{Name: "tgcidr", Label: "Подсети Telegram", Help: "проверка подсетей Telegram (cidr.txt) по маршруту", TG: true, Menu: menu.Net, Run: cmdTGCIDR},
		{Name: "ifaces", Label: "Интерфейсы (текст)", Help: "интерфейсы NDMS (RCI)", TG: true, Run: cmdIfaces},
	}
}

func cmdIP(ctx context.Context, env *core.Env, args []string) error {
	var wan netip.Addr
	if len(args) > 0 {
		wan, _ = netip.ParseAddr(args[0])
	} else if a, _ := detectWANAddr(ctx, env); a != "" {
		wan, _ = netip.ParseAddr(a)
	}
	r, err := ipcheck.Check(ctx, wan, env.Cfg.List("ip.services", ipcheck.DefaultServices))
	if err != nil {
		return err
	}
	fmt.Fprintln(env.Out, r)
	return nil
}

func cmdTG(ctx context.Context, env *core.Env, args []string) error {
	routes := tgRoutes(ctx, env)
	if len(args) > 0 {
		routes = nil
		for _, a := range args {
			routes = append(routes, netx.Route(a))
		}
	}
	for _, r := range routes {
		fmt.Fprintln(env.Out, tgcheck.ProbeRoute(ctx, r))
	}
	return nil
}

func cmdTGCIDR(ctx context.Context, env *core.Env, args []string) error {
	r := netx.Route("direct")
	if len(args) > 0 {
		r = netx.Route(args[0])
	}
	cidrs := tgcheck.FetchCIDR(ctx, r, "/opt/var/rtk-tg-cidr.txt")
	res := tgcheck.ProbeCIDR(ctx, r, cidrs)
	ok := 0
	var sb strings.Builder
	for _, c := range cidrs {
		if v, seen := res[c]; seen {
			mark := "❌"
			if v {
				mark = "✅"
				ok++
			}
			fmt.Fprintf(&sb, "%s %s\n", mark, c)
		}
	}
	fmt.Fprintf(env.Out, "маршрут %s: доступно %d из %d IPv4-подсетей\n%s", r, ok, len(res), sb.String())
	return nil
}

func cmdIfaces(ctx context.Context, env *core.Env, args []string) error {
	rci := keenetic.New()
	ifs, err := rci.Interfaces()
	if err != nil {
		return fmt.Errorf("RCI недоступен (не Keenetic или NDMS не отвечает): %w", err)
	}
	for id, i := range ifs {
		fmt.Fprintf(env.Out, "%-22s %-10s %-6s %s %s\n", id, i.Type, i.State, i.Address, i.Descr)
	}
	return nil
}
