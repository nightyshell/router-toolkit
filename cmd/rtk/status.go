package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
)

// statusText — ответ на /status в боте и сводка в конце rtk setup.
func statusText(ctx context.Context, env *core.Env, route string) string {
	var sb strings.Builder
	name := env.Cfg.Str("router.name", "")
	if name == "" {
		name = "роутер"
	}
	fmt.Fprintf(&sb, "📟 «%s» — rtk %s (%s/%s)\n", name, version, runtime.GOOS, runtime.GOARCH)
	if id := env.Cfg.Str("router.id", ""); len(id) >= 8 {
		fmt.Fprintf(&sb, "ID роутера: %s…\n", id[:8])
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
				d := time.Duration(sec) * time.Second
				fmt.Fprintf(&sb, "Аптайм: %dд %dч %dмин\n", int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60)
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		var total, avail string
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) >= 2 {
				switch f[0] {
				case "MemTotal:":
					total = f[1]
				case "MemAvailable:":
					avail = f[1]
				}
			}
		}
		if t, e1 := strconv.Atoi(total); e1 == nil {
			a, _ := strconv.Atoi(avail)
			fmt.Fprintf(&sb, "Память: свободно %d из %d МБ\n", a/1024, t/1024)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if w, err := keenetic.New().DetectWAN(cctx, env.Cfg.Str("remote.wan_id", "")); err == nil {
		linux := w.Linux
		if linux == "" {
			linux = "?"
		}
		fmt.Fprintf(&sb, "WAN: %s, Linux: %s, %s\n", w.ID, linux, w.Address)
	} else {
		fmt.Fprintf(&sb, "WAN: не определён (%v)\n", err)
	}
	if u := env.Cfg.Str("bot.username", ""); u != "" {
		fmt.Fprintf(&sb, "Бот: @%s\n", u)
	}
	if route != "" {
		fmt.Fprintf(&sb, "Маршрут до Telegram: %s\n", route)
	}
	return strings.TrimRight(sb.String(), "\n")
}
