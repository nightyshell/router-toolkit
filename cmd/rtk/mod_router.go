//go:build !no_router

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/keenetic"
)

// Модуль router: слой доступа к функциям веб-интерфейса Keenetic (RCI/ndmc).
type routerMod struct{}

func init() { core.Register(routerMod{}) }

func (routerMod) Name() string                           { return "router" }
func (routerMod) Start(context.Context, *core.Env) error { return nil }

func (routerMod) Commands() []core.Command {
	var cmds []core.Command
	for _, f := range keenetic.Features {
		f := f
		cmds = append(cmds, core.Command{
			Name: f.ID, Help: f.Title + " [" + string(f.Ev) + "]", TG: true, Admin: f.Danger, Menu: f.Menu,
			Run: func(ctx context.Context, env *core.Env, a []string) error { return runFeature(ctx, env, f, a) },
		})
	}
	cmds = append(cmds, core.Command{Name: "probe", Help: "проверить, какие функции реально отвечают на этом роутере", TG: true, Menu: "📊 Система", Run: cmdProbe})
	return cmds
}

func runFeature(ctx context.Context, env *core.Env, f keenetic.Feature, a []string) error {
	if f.Path != "" {
		raw, err := keenetic.New().Raw(f.Path)
		if err != nil {
			return fmt.Errorf("%s: RCI не ответил (%v). Возможно, в этой сборке функции нет", f.Title, err)
		}
		fmt.Fprintln(env.Out, keenetic.Pretty(raw, 3500))
		return nil
	}
	cmd := f.CLI
	if strings.Contains(cmd, "%s") {
		if len(a) == 0 {
			return errors.New("нужен аргумент")
		}
		cmd = fmt.Sprintf(cmd, a[0])
	}
	// подтверждение для Danger уже запрошено в core.Exec (Command.Admin)
	out, err := keenetic.Ndmc(ctx, cmd)
	fmt.Fprintln(env.Out, out)
	return err
}

// cmdProbe — опрос всех путей чтения; результат показывает, что работает в этой сборке.
func cmdProbe(ctx context.Context, env *core.Env, _ []string) error {
	r := keenetic.New()
	for _, f := range keenetic.Features {
		if f.Path == "" {
			continue
		}
		_, err := r.Raw(f.Path)
		mark := "✅"
		if err != nil {
			mark = "❌"
		}
		fmt.Fprintf(env.Out, "%s %-12s %s\n", mark, f.ID, f.Path)
	}
	return nil
}
