package main

import (
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/netx"
	"github.com/OWNER/router-toolkit/internal/tgcheck"
)

// tgRoutes — цепочка маршрутов до Telegram: tg.routes из конфига, direct,
// поднятые интерфейсы, затем локальные прокси (tg.proxies), затем WARP-интерфейс (tg.warp_iface).
func tgRoutes(env *core.Env) []netx.Route {
	proxies := env.Cfg.List("tg.proxies", nil)
	if w := env.Cfg.Str("tg.warp_iface", ""); w != "" {
		proxies = append(proxies, "iface:"+w)
	}
	return tgcheck.Candidates(env.Cfg.List("tg.routes", nil), proxies)
}
