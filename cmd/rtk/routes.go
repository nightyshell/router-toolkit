package main

import (
	"context"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
)

// tgRoutes — цепочка до Telegram. Определённый WAN (в том числе WifiStation)
// ставится сразу после явных tg.routes, чтобы проба шла через фактический выход,
// а не через случайный интерфейс и не через устаревшее допущение eth3.
func tgRoutes(ctx context.Context, env *core.Env) []netx.Route {
	var prefer []string
	if linux := wanLinux(ctx, env); linux != "" {
		prefer = append(prefer, "iface:"+linux)
	}
	proxies := env.Cfg.List("tg.proxies", nil)
	if w := env.Cfg.Str("tg.warp_iface", ""); w != "" {
		proxies = append(proxies, "iface:"+w)
	}
	return tgcheck.Candidates(env.Cfg.List("tg.routes", nil), prefer, proxies)
}

// wanLinux — системное имя текущего WAN. Пусто, если RCI недоступен
// (не подставляем eth3). override: remote.wan_iface (Linux) или remote.wan_id (NDMS).
func wanLinux(ctx context.Context, env *core.Env) string {
	if s := env.Cfg.Str("remote.wan_iface", ""); s != "" {
		return s
	}
	w, err := keenetic.New().DetectWAN(ctx, env.Cfg.Str("remote.wan_id", ""))
	if err != nil {
		return ""
	}
	return w.Linux
}

func detectWANAddr(ctx context.Context, env *core.Env) (addr string, id string) {
	if a := env.Cfg.Str("ip.wan_addr", ""); a != "" {
		return a, "ip.wan_addr"
	}
	w, err := keenetic.New().DetectWAN(ctx, env.Cfg.Str("remote.wan_id", ""))
	if err != nil {
		return "", ""
	}
	return w.Address, w.ID
}
