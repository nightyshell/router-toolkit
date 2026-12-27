package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
)

func updChannel(env *core.Env) string {
	if env == nil {
		return selfupdate.ChannelMain
	}
	return selfupdate.Channel(env.Cfg)
}

func updLatest(ctx context.Context, hc *http.Client, env *core.Env, ch string) (selfupdate.Release, error) {
	return selfupdate.LatestChannel(ctx, hc, updRepo(env), ch)
}

// runUpdateChannel — `rtk update channel [main|dev]` и `rtk self-update channel [main|dev]`.
func runUpdateChannel(env *core.Env, args []string) int {
	if len(args) == 0 {
		fmt.Println("канал обновлений:", selfupdate.DescribeChannel(updChannel(env)))
		return 0
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "использование: rtk update channel [main|dev]")
		return 2
	}
	changed, err := selfupdate.SetChannel(env.Cfg, args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		return 2
	}
	fmt.Println("канал обновлений:", selfupdate.DescribeChannel(updChannel(env)))
	if !changed {
		fmt.Println("без изменений")
	}
	return 0
}

func runUpdateCLI(ctx context.Context, env *core.Env, args []string) int {
	if len(args) > 0 && args[0] == "channel" {
		return runUpdateChannel(env, args[1:])
	}
	return runSelfUpdate(ctx, env, args)
}
