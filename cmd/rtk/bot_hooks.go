//go:build !no_tgbot

package main

import (
	"context"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/setup"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// botHooks — функции для мастеров бота. Реализации remote подключаются в bot_hooks_remote.go.
func botHooks(env *core.Env, route func() string) tgbot.Hooks {
	h := tgbot.Hooks{
		Rename: func(name string) error {
			name = setup.CleanName(name)
			if name == "" {
				return errEmptyName
			}
			return env.Cfg.Update(map[string]string{"router.name": name})
		},
	}
	h.IPStatus = func(ctx context.Context) string { return ipStatusLine(ctx, env) }
	fillDDNSHooks(&h, env)
	fillRemoteHooks(&h, env)
	fillDebugHooks(&h, env)
	fillUIHooks(&h, env, route)
	fillStorageHooks(&h)
	return h
}

var errEmptyName = errString("имя не может быть пустым")

type errString string

func (e errString) Error() string { return string(e) }
