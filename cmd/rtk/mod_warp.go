//go:build !no_warp

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"fmt"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
	"github.com/nightyshell/router-toolkit/internal/warp"
)

type warpMod struct{}

func init() { core.Register(warpMod{}) }

func (warpMod) Name() string                           { return "warp" }
func (warpMod) Start(context.Context, *core.Env) error { return nil }

func (warpMod) Commands() []core.Command {
	return []core.Command{
		{Name: "register", Label: "Получить профиль WARP", Help: "получить бесплатный профиль WARP (wgcf скачивается и удаляется)", TG: true, Menu: menu.Net, Admin: true,
			Run: func(ctx context.Context, env *core.Env, _ []string) error {
				// GitHub может быть недоступен напрямую — используем первый рабочий маршрут.
				r, _ := tgcheck.Select(ctx, tgRoutes(ctx, env))
				if r == "" {
					r = netx.Route("direct")
				}
				hc, err := netx.HTTPClient(r, 3*time.Minute)
				if err != nil {
					return err
				}
				dir := env.Cfg.Str("warp.dir", "/opt/etc/rtk/warp")
				p, err := warp.Register(ctx, hc, dir, env.Out)
				if err != nil {
					return err
				}
				fmt.Fprintf(env.Out, "профиль: %s/wgcf-profile.conf, endpoint %s, адрес %s\n", dir, p.Endpoint, p.Address4)
				if err := warp.Apply(p); err != nil {
					fmt.Fprintln(env.Out, err)
				}
				return nil
			}},
	}
}
