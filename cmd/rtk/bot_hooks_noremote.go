//go:build !no_tgbot && no_remote

package main

import (
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

func fillRemoteHooks(*tgbot.Hooks, *core.Env) {}
