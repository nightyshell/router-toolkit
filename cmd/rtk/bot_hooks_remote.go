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
	h.AccessClose = func(app string) bool { return closeAccessFull(context.Background(), env, app) }
	h.AccessExtend = extendAccess
	h.RemoteHeader = remoteHeaderHTML
	h.CloudPub = func() (bool, string) { return cloudpubState(env) }
	h.CloudPubConnect = func(ctx context.Context, secret string) (string, error) { return cloudpubConnect(ctx, env, secret) }
	h.CloudPubOff = func() error { return cloudpubDisconnect(env) }
}
