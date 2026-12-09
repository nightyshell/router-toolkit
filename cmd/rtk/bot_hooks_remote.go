//go:build !no_tgbot && !no_remote

package main

import (
	"context"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

func fillRemoteHooks(h *tgbot.Hooks, env *core.Env) {
	h.Apps = openApps
	h.IPKind = func(ctx context.Context) (bool, string) { return ipKind(ctx, env) }
	h.Opens = openAccesses
	h.AccessRefresh = refreshAccess
	h.AccessClose = closeAccessByButton
}
