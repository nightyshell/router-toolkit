//go:build !no_sys

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/render"
)

type sysMod struct{}

func init() { core.Register(sysMod{}) }

func (sysMod) Name() string                           { return "sys" }
func (sysMod) Start(context.Context, *core.Env) error { return nil }

func (sysMod) Commands() []core.Command {
	return []core.Command{
		{Name: "info", Label: "О программе rtk", Help: "версия rtk, память, аптайм, RSS самого rtk", TG: true, Menu: menu.Entware, Run: func(ctx context.Context, env *core.Env, _ []string) error {
			fmt.Fprint(env.Out, sysInfoText())
			return nil
		}},
	}
}

func kbOf(line string) (int, bool) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(f[1])
	return n, err == nil
}

// sysInfoText: версия rtk, память роутера и самого rtk в МБ и процентах, аптайм.
func sysInfoText() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "rtk %s, %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		var total, avail int
		for _, l := range strings.Split(string(b), "\n") {
			switch {
			case strings.HasPrefix(l, "MemTotal:"):
				total, _ = kbOf(l)
			case strings.HasPrefix(l, "MemAvailable:"):
				avail, _ = kbOf(l)
			}
		}
		if total > 0 {
			used := total - avail
			fmt.Fprintf(&sb, "Память роутера: занято %d из %d МБ (%d%%)\n", used/1024, total/1024, used*100/total)
		}
	}
	if b, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "VmRSS:") {
				if n, ok := kbOf(l); ok {
					fmt.Fprintf(&sb, "Память, занятая rtk: %.1f МБ\n", float64(n)/1024)
					if ckb, cn := childrenRSS("/proc", os.Getpid()); cn > 0 {
						fmt.Fprintf(&sb, "  + клиенты туннелей (%d шт.): %.1f МБ, всего %.1f МБ\n", cn, float64(ckb)/1024, float64(n+ckb)/1024)
					}
				}
			}
		}
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
				fmt.Fprintf(&sb, "Роутер работает: %s\n", render.Uptime(sec))
			}
		}
	}
	return sb.String()
}
