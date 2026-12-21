//go:build !no_remote

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
)

// cfRoot — корень ФС для установки cloudflared (подменяется в тестах).
var cfRoot = "/"

// cfInstall/cfRemove подменяются в тестах.
var (
	cfInstall = appcat.InstallCloudflared
	cfRemove  = appcat.RemoveCloudflared
)

func cfStatusText(env *core.Env, e tunnel.CFEnv) string {
	var b strings.Builder
	b.WriteString("☁️ Резервный Cloudflare (cloudflared)\n")
	if cfEnabled(env) {
		b.WriteString("Состояние: включён — участвует в «Открыть доступ» и «Отладке».\n")
	} else {
		b.WriteString("Состояние: выключен (по умолчанию). Нужен, только если остальные туннели не поднимаются.\n")
	}
	if e.Installed {
		b.WriteString("Программа: установлена.\n")
	} else {
		b.WriteString("Программа: не установлена (~25 МБ; на USB, если он есть).\n")
	}
	fmt.Fprintf(&b, "Память: всего %d МБ, свободно %d МБ (процесс занимает ~35 МБ).\n", e.TotalMB, e.AvailMB)
	if why := tunnel.CFEligible(e); why != "" && !cfEnabled(env) {
		b.WriteString("Недоступен: " + why + ".\n")
	}
	return b.String()
}

func cmdCloudflare(ctx context.Context, env *core.Env, a []string) error {
	act := ""
	if len(a) > 0 {
		act = a[0]
	}
	e := cfProbe()
	if act == "" || act == "status" {
		fmt.Fprint(env.Out, cfStatusText(env, e))
		if act == "status" || env.UI == nil {
			return nil
		}
		var opts []core.Choice
		if !cfEnabled(env) && tunnel.CFEligible(e) == "" {
			l := "☁️ Включить"
			if !e.Installed {
				l = "☁️ Установить и включить (~25 МБ, ~35 МБ RAM)"
			}
			opts = append(opts, core.Choice{ID: "on", Label: l})
		}
		if cfEnabled(env) {
			opts = append(opts, core.Choice{ID: "off", Label: "⏸ Выключить"})
		}
		if e.Installed {
			opts = append(opts, core.Choice{ID: "remove", Label: "🗑 Удалить (освободить ~25 МБ)", Danger: true})
		}
		if len(opts) == 0 {
			return nil
		}
		ch, err := env.UI.Choose(ctx, "Что сделать?", opts)
		if err != nil {
			return err
		}
		act = ch
	}
	switch act {
	case "on":
		return cfTurnOn(ctx, env, e)
	case "off":
		if err := env.Cfg.Update(map[string]string{cfKey: ""}); err != nil {
			return err
		}
		stopProvider("cloudflared")
		fmt.Fprintln(env.Out, "⏸ Резервный Cloudflare выключен — rtk его больше не запускает.")
		return nil
	case "remove":
		if env.UI != nil {
			ok, err := env.UI.Confirm(ctx, "Удалить cloudflared? Освободится ~25 МБ.", "cloudflared")
			if err != nil || !ok {
				return core.ErrCancelled
			}
		}
		done, err := appcat.Begin("удаление cloudflared")
		if err != nil {
			return err
		}
		defer done()
		_ = env.Cfg.Update(map[string]string{cfKey: ""})
		stopProvider("cloudflared")
		if err := cfRemove(ctx, cfRoot, env.Out); err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "🗑 cloudflared удалён.")
		return nil
	}
	return errors.New("cloudflare [status|on|off|remove]")
}

// cfTurnOn: проверка памяти и места → установка (на USB, если есть) → включение.
func cfTurnOn(ctx context.Context, env *core.Env, e tunnel.CFEnv) error {
	if why := tunnel.CFEligible(e); why != "" {
		return errors.New("резервный Cloudflare недоступен: " + why)
	}
	if !e.Installed {
		usb, _ := tunnel.CFPlace(e)
		where, mount := "во встроенную память", ""
		if usb {
			where, mount = "на USB ("+e.USB+")", e.USB
		}
		if env.UI != nil {
			ok, err := env.UI.Confirm(ctx, "Установить cloudflared (~25 МБ) "+where+"? Работающий туннель занимает ~35 МБ памяти.", "cloudflared")
			if err != nil || !ok {
				return core.ErrCancelled
			}
		}
		done, err := appcat.Begin("установка cloudflared")
		if err != nil {
			return err
		}
		pctx, stop := appProgress(ctx, env.Progress, "☁️ Установка cloudflared")
		err = cfInstall(pctx, cfRoot, mount, env.Out)
		stop()
		done()
		if err != nil {
			return fmt.Errorf("установка cloudflared: %w", err)
		}
	}
	if err := env.Cfg.Update(map[string]string{cfKey: "1"}); err != nil {
		return err
	}
	fmt.Fprintln(env.Out, "☁️ Резервный Cloudflare включён. Откройте доступ заново — он будет среди туннелей.")
	return nil
}

// cfOffer — строка и кнопка под экраном доступа, когда ни один туннель не поднялся.
func cfOffer(env *core.Env, up int) (string, [][2]string) {
	if cfEnabled(env) {
		return "", nil
	}
	ok, why := tunnel.CanOfferCloudflared(up > 0, cfProbe())
	if ok {
		return "\n\n☁️ Ни один туннель не поднялся. Можно включить резервный Cloudflare (~25 МБ места, ~35 МБ памяти).",
			[][2]string{{"☁️ Включить резервный Cloudflare", "c:remote_cloudflare"}}
	}
	if why != "" {
		return "\n\n☁️ Резервный Cloudflare не предлагаю: " + why + ".", nil
	}
	return "", nil
}
