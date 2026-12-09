//go:build !no_tgbot && no_remote

package main

import (
	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/tgbot"
)

func fillRemoteHooks(*tgbot.Hooks, *core.Env) {}
