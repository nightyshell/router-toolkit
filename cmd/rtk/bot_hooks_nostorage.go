//go:build !no_tgbot && no_storage

package main

import "github.com/nightyshell/router-toolkit/internal/tgbot"

func fillStorageHooks(*tgbot.Hooks) {}
