//go:build !no_sys

package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/OWNER/router-toolkit/internal/core"
)

type sysMod struct{}

func init() { core.Register(sysMod{}) }

func (sysMod) Name() string                           { return "sys" }
func (sysMod) Start(context.Context, *core.Env) error { return nil }

func (sysMod) Commands() []core.Command {
	return []core.Command{
		{Name: "info", Label: "Сведения о системе", Help: "архитектура, память, аптайм, RSS самого rtk", TG: true, Menu: "📊 Система", Run: func(ctx context.Context, env *core.Env, _ []string) error {
			fmt.Fprintf(env.Out, "rtk %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
			if b, err := os.ReadFile("/proc/meminfo"); err == nil {
				for _, l := range strings.Split(string(b), "\n")[:3] {
					fmt.Fprintln(env.Out, l)
				}
			}
			if b, err := os.ReadFile("/proc/self/status"); err == nil {
				for _, l := range strings.Split(string(b), "\n") {
					if strings.HasPrefix(l, "VmRSS") {
						fmt.Fprintln(env.Out, "rtk", l)
					}
				}
			}
			if b, err := os.ReadFile("/proc/uptime"); err == nil {
				fmt.Fprintln(env.Out, "uptime(s):", strings.Fields(string(b))[0])
			}
			return nil
		}},
	}
}
