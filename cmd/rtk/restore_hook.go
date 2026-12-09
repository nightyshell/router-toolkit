//go:build !no_remote

package main

import "github.com/nightyshell/router-toolkit/internal/core"

func restoreAccessesHook(env *core.Env) { RestoreAccesses(env) }
