//go:build !no_pkg

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/backup"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/memlimit"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

type appcatMod struct{}

func init() { core.Register(appcatMod{}) }

func (appcatMod) Name() string                           { return "apps" }
func (appcatMod) Start(context.Context, *core.Env) error { return nil }

func (appcatMod) Commands() []core.Command {
	return []core.Command{
		{Name: "catalog", Label: "Каталог утилит (1 клик)", Help: "z2k, nfqws2, awg-manager, firc, magitrickle, sing-box — установка/обновление/удаление", TG: true, Menu: menu.Apps, Run: cmdAppCatalog},
	}
}

func cmdAppCatalog(ctx context.Context, env *core.Env, a []string) error {
	var pkgs []storage.OpkgPkg
	if b, err := os.ReadFile("/opt/lib/opkg/status"); err == nil {
		pkgs = storage.ParseStatus(b)
	}
	sizes := map[string]storage.AppSize{}
	for _, s := range storage.AppSizes("/", pkgs) {
		sizes[s.Spec.ID] = s
	}

	appID := ""
	if len(a) > 0 {
		appID = a[0]
	} else {
		var ch []core.Choice
		for _, app := range appcat.Catalog {
			st := "не установлено"
			if s, ok := sizes[app.ID]; ok && s.Installed {
				st = "установлено · " + storage.Human(s.Size)
				if s.OnUSB {
					st += " (USB)"
				}
			}
			ch = append(ch, core.Choice{ID: app.ID, Label: app.Name + " · " + st, Detail: app.Desc})
		}
		var err error
		appID, err = env.UI.Choose(ctx, "🧩 Каталог утилит Entware (в один клик):\nВыберите приложение:", ch)
		if err != nil {
			return err
		}
	}

	app, ok := appcat.Find(appID)
	if !ok {
		return fmt.Errorf("неизвестное приложение %q", appID)
	}
	ms, _ := storage.Mounts()
	opt, _ := storage.OptUsage(ms)
	usbMount := findUSBDir("APPS", "RTK", "RTKUTIL", "DATA")
	var usbAvail uint64
	if usbMount != "" {
		usbAvail = backup.FreeBytes(usbMount)
	}
	ramMB := memlimit.TotalRAMMiB("/proc/meminfo")
	chk := appcat.Check(app, opt.Avail, usbAvail, ramMB)
	cur := sizes[app.ID]

	var info strings.Builder
	fmt.Fprintf(&info, "📦 %s\n%s\n\nПримерный размер: ~%d МиБ · Мин. RAM: %d МБ (рек. %d МБ)\n",
		app.Name, app.Desc, app.EstDiskMB, app.MinRAMMB, app.RecRAMMB)
	if cur.Installed {
		fmt.Fprintf(&info, "Статус: установлено (%s)\n", storage.Human(cur.Size))
	} else {
		fmt.Fprintln(&info, "Статус: не установлено")
	}
	for _, e := range chk.Errors {
		fmt.Fprintln(&info, "❌ "+e)
	}
	for _, w := range chk.Warnings {
		fmt.Fprintln(&info, "⚠️ "+w)
	}
	if app.Unverified != "" {
		fmt.Fprintf(&info, "ℹ️ Не проверено на железе: %s\n", app.Unverified)
	}

	var acts []core.Choice
	if !cur.Installed && chk.OK {
		lbl := "⬇️ Установить"
		if chk.UseUSB {
			lbl += " (на USB + симлинки)"
		}
		acts = append(acts, core.Choice{ID: "install", Label: lbl})
	}
	if cur.Installed {
		acts = append(acts,
			core.Choice{ID: "update", Label: "🔄 Обновить"},
			core.Choice{ID: "uninstall", Label: "🗑 Удалить", Danger: true},
		)
	}
	if len(acts) == 0 {
		fmt.Fprint(env.Out, info.String())
		return nil
	}
	act, err := env.UI.Choose(ctx, info.String(), acts)
	if err != nil {
		return err
	}

	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	archOut, _ := exec.CommandContext(cctx, "opkg", "print-architecture").Output()
	cancel()
	repoArch := appcat.EntwareRepoArch(string(archOut), runtime.GOARCH)
	targetUSB := ""
	if chk.UseUSB || cur.OnUSB {
		targetUSB = usbMount
	}

	switch act {
	case "install":
		ok, err := env.UI.Confirm(ctx, "Установить "+app.Name+"?", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		rlog.PersistEvent("apps install: %s (usb=%q)", app.ID, targetUSB)
		return appcat.Install(ctx, "/", app, targetUSB, repoArch, env.Out)
	case "update":
		rlog.PersistEvent("apps update: %s", app.ID)
		return appcat.Update(ctx, "/", app, targetUSB, repoArch, env.Out)
	case "uninstall":
		ok, err := env.UI.Confirm(ctx, "Остановить и удалить "+app.Name+"?", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		rlog.PersistEvent("apps uninstall: %s", app.ID)
		return appcat.Uninstall(ctx, "/", app, usbMount, env.Out)
	}
	return nil
}
