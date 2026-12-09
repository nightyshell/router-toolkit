//go:build !no_pkg

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/pkg"
)

type pkgMod struct{}

func init() { core.Register(pkgMod{}) }

func (pkgMod) Name() string                           { return "pkg" }
func (pkgMod) Start(context.Context, *core.Env) error { return nil }

func (pkgMod) Commands() []core.Command {
	return []core.Command{
		{Name: "profiles", Label: "Наборы пакетов", Help: "наборы пакетов", TG: true, Menu: "📦 Пакеты", Run: func(ctx context.Context, env *core.Env, _ []string) error {
			for _, p := range pkg.Profiles {
				heavy := ""
				if p.Heavy {
					heavy = " [тяжёлый — ставить на USB]"
				}
				fmt.Fprintf(env.Out, "%-20s %s%s\n   %v\n", p.ID, p.Help, heavy, p.Pkgs)
			}
			return nil
		}},
		{Name: "profile", Label: "Установить набор", Help: "установить набор: profile storage", TG: true, Menu: "📦 Пакеты", Admin: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			if len(a) == 0 {
				return errors.New("укажите профиль")
			}
			for _, p := range pkg.Profiles {
				if p.ID == a[0] {
					if err := pkg.Update(ctx, env.Out); err != nil {
						return err
					}
					return pkg.Install(ctx, env.Out, p.Pkgs...)
				}
			}
			return fmt.Errorf("нет профиля %q", a[0])
		}},
		{Name: "install", Label: "Установить пакет", Help: "opkg install <пакеты>", TG: true, Menu: "📦 Пакеты", Admin: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			return pkg.Install(ctx, env.Out, a...)
		}},
		{Name: "remove", Label: "Удалить пакет", Help: "opkg remove <пакеты>", TG: true, Menu: "📦 Пакеты", Admin: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			return pkg.Remove(ctx, env.Out, a...)
		}},
		{Name: "upgradable", Label: "Доступные обновления", Help: "что можно обновить", TG: true, Menu: "📦 Пакеты", Run: func(ctx context.Context, env *core.Env, a []string) error {
			if err := pkg.Update(ctx, env.Out); err != nil {
				return err
			}
			return pkg.Upgradable(ctx, env.Out)
		}},
	}
}
