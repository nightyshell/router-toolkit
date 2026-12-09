//go:build !no_remote && !no_tgbot

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/OWNER/router-toolkit/internal/apps"
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/ipcheck"
	"github.com/OWNER/router-toolkit/internal/remote"
	"github.com/OWNER/router-toolkit/internal/tgbot"
)

// openApps — приложения для мастера «Открыть доступ».
func openApps() []tgbot.AppInfo {
	lp := apps.ListeningPorts()
	var out []tgbot.AppInfo
	for _, a := range apps.Catalog {
		out = append(out, tgbot.AppInfo{ID: a.ID, Name: a.Name, Port: a.ActualPort(), Running: lp[a.ActualPort()], HTTP: a.Proto == "http"})
	}
	return out
}

// ipKind — белый/серый IP для выбора способа доступа.
func ipKind(ctx context.Context, env *core.Env) (white bool, text string) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := ipcheck.Check(cctx, ipAddrFromCfg(cctx, env), env.Cfg.List("ip.services", ipcheck.DefaultServices))
	if err != nil {
		return false, "Тип IP определить не удалось: " + err.Error()
	}
	mode := env.Cfg.Str("remote.mode", "auto")
	if r.White && mode == "tunnel" {
		return false, r.String() + "\nremote.mode = tunnel: доступен только туннель"
	}
	return r.White, r.String()
}

// openAccesses — открытые доступы (правила WAN + туннели в памяти демона).
func openAccesses() []tgbot.OpenAccess {
	var out []tgbot.OpenAccess
	st := remote.Load()
	st.Prune(time.Now())
	for _, r := range st.Rules {
		out = append(out, tgbot.OpenAccess{App: r.App, Title: remote.AppTitle(r.App), Kind: "порт на WAN",
			Detail: fmt.Sprintf(":%d", r.Port), Expires: r.Expires})
	}
	tunMu.Lock()
	for app, ss := range sessions {
		out = append(out, tgbot.OpenAccess{App: app, Title: remote.AppTitle(app), Kind: "туннель " + ss.Provider,
			Detail: accessURL(app, ss), Expires: tunExpiry[app]})
	}
	tunMu.Unlock()
	return out
}
