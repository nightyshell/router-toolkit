//go:build !no_tgbot && no_router

package main

import (
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

func fillDDNSHooks(*tgbot.Hooks, *core.Env) {}
