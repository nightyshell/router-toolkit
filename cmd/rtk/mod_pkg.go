//go:build !no_pkg

package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/deps"
	"github.com/nightyshell/router-toolkit/internal/pkg"
)

type pkgMod struct{}

func init() { core.Register(pkgMod{}) }

func (pkgMod) Name() string                           { return "pkg" }
func (pkgMod) Start(context.Context, *core.Env) error { return nil }

func (pkgMod) Commands() []core.Command {
	return []core.Command{
		{Name: "profiles", Label: "Наборы пакетов", Help: "наборы пакетов", TG: true, Menu: menu.Apps, Run: func(ctx context.Context, env *core.Env, _ []string) error {
			for _, p := range pkg.Profiles {
				heavy := ""
				if p.Heavy {
					heavy = " [тяжёлый — ставить на USB]"
				}
				fmt.Fprintf(env.Out, "%-20s %s%s\n   %v\n", p.ID, p.Help, heavy, p.Pkgs)
			}
			return nil
		}},
		{Name: "profile", Label: "Установить набор", Help: "установить набор: profile storage", TG: true, Admin: true, Warn: "Пакеты будут скачаны и установлены на флешку.", Run: func(ctx context.Context, env *core.Env, a []string) error {
			if len(a) == 0 {
				return errors.New("укажите профиль")
			}
			env.SetLog() // журнал установки набора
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
		{Name: "ensure", Help: "ensure <программа...>: поставить пакеты, дающие недостающие программы (parted, mkfs.ext4, tune2fs, ssh …); --dry — только показать", Run: func(ctx context.Context, env *core.Env, a []string) error {
			env.SetLog()
			dry := false
			var bins []string
			for _, x := range a {
				if x == "--dry" {
					dry = true
				} else {
					bins = append(bins, x)
				}
			}
			if len(bins) == 0 {
				return errors.New("укажите программы, например: ensure parted mkfs.ext4")
			}
			needs, unknown := deps.ForBins(bins...)
			if len(unknown) > 0 {
				return fmt.Errorf("не знаю пакет для: %s", strings.Join(unknown, ", "))
			}
			if dry {
				fmt.Fprintf(env.Out, "не хватает пакетов: %v\n", deps.Missing(needs...))
				return nil
			}
			return deps.Ensure(ctx, env.Out, needs...)
		}},
		{Name: "install", Label: "Установить пакет", Help: "install <пакеты>", TG: true, Admin: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			env.SetLog()
			return pkg.Install(ctx, env.Out, a...)
		}},
		{Name: "remove", Label: "Удалить пакет", Help: "remove <пакеты>", TG: true, Admin: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			env.SetLog()
			return pkg.Remove(ctx, env.Out, a...)
		}},
		{Name: "upgradable", Label: "Что можно обновить", Help: "что можно обновить", TG: true, Menu: menu.Apps, Run: func(ctx context.Context, env *core.Env, a []string) error {
			if err := pkg.Update(ctx, env.Out); err != nil {
				return err
			}
			return pkg.Upgradable(ctx, env.Out)
		}},
		{Name: "installed", Label: "Установленные пакеты", Help: "установленные пакеты", TG: true, Menu: menu.Apps, Run: func(ctx context.Context, env *core.Env, a []string) error {
			q := ""
			if len(a) > 0 {
				q = a[0]
			}
			list, err := pkg.Installed(ctx, q)
			if err != nil {
				return err
			}
			fmt.Fprintf(env.Out, "Установлено пакетов: %d\n\n", len(list))
			for _, p := range list {
				fmt.Fprintf(env.Out, "• %s %s\n", p.Name, p.Version)
			}
			return nil
		}},
		{Name: "update", Label: "Обновить списки пакетов", Help: "обновить списки пакетов", TG: true, Run: func(ctx context.Context, env *core.Env, a []string) error {
			env.SetLog()
			if err := pkg.Update(ctx, env.Out); err != nil {
				return err
			}
			fmt.Fprintln(env.Out, "✅ Списки пакетов обновлены")
			return nil
		}},
		{Name: "upgrade", Label: "Обновить все пакеты", Help: "обновить все пакеты", TG: true, Menu: menu.Apps, Admin: true,
			Warn: "Будут скачаны и обновлены все пакеты Entware. Это может занять несколько минут; обновление может перезапустить службы.",
			Run: func(ctx context.Context, env *core.Env, a []string) error {
				env.SetLog()
				if err := pkg.UpgradeAll(ctx, env.Out); err != nil {
					return err
				}
				fmt.Fprintln(env.Out, "✅ Пакеты обновлены")
				return nil
			}},
	}
}
