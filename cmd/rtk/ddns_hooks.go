//go:build !no_tgbot && !no_router

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/netrules"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// Управление DDNS из бота. Чтение — running-config и GET /rci/show/dyndns; запись — только ndmc
// (dyndns profile …, interface … dyndns profile/update) и system configuration save. Пароли не читаются,
// не сохраняются и не попадают ни в журнал, ни в текст ошибки.

var (
	ddnsConfig = func(ctx context.Context) (string, error) { return runConfig(ctx) }
	ddnsRCI    = func() []byte { b, _ := keenetic.New().Raw("show/dyndns"); return b }
	ddnsNdmc   = keenetic.NdmcSession
	ddnsWAN    = func(ctx context.Context, env *core.Env) string {
		_, id := detectWANAddr(ctx, env)
		if id == "ip.wan_addr" { // задан вручную — имени интерфейса нет
			return ""
		}
		return id
	}
)

func ddnsLoad(ctx context.Context) ([]netrules.DDNSConfig, error) {
	cfg, err := ddnsConfig(ctx)
	if err != nil {
		return nil, err
	}
	list := netrules.ParseDDNS(cfg)
	list = netrules.ApplyDDNSBindings(list, cfg)
	return netrules.MergeDDNSStatus(list, ddnsRCI()), nil
}

func ddnsFind(ctx context.Context, name string) (netrules.DDNSConfig, error) {
	list, err := ddnsLoad(ctx)
	if err != nil {
		return netrules.DDNSConfig{}, err
	}
	for _, d := range list {
		if d.Name == name {
			return d, nil
		}
	}
	return netrules.DDNSConfig{}, fmt.Errorf("профиль «%s» не найден", name)
}

// ddnsApply — выполнить команды; secret вырезается из любого вывода ndmc.
func ddnsApply(ctx context.Context, label string, cmds []string, secret string) error {
	rlog.PersistEvent("ddns %s (%d команд)", label, len(cmds))
	out, err := ddnsNdmc(ctx, cmds)
	if err == nil && !ndmcFailed(out, nil) {
		return nil
	}
	if secret != "" {
		out = strings.ReplaceAll(out, secret, "***")
	}
	if len(out) > 300 {
		out = out[:300] + "…"
	}
	if err == nil {
		err = errors.New("роутер не принял команду")
	}
	return fmt.Errorf("%v — %s", err, strings.TrimSpace(out))
}

// ddnsOriginal — оригинальный ли Keenetic (по GET /rci/show/version; router.original = yes/no — вручную).
var ddnsOriginal = func(env *core.Env) bool {
	if env != nil && env.Cfg != nil {
		switch env.Cfg.Str("router.original", "auto") {
		case "yes", "true", "1":
			return true
		case "no", "false", "0":
			return false
		}
	}
	raw, err := keenetic.New().Raw("show/version")
	return err == nil && render.ParseVersion(raw).OriginalKeenetic()
}

// ddnsWorthShowing — показывать ли DDNS в «🌍 Доменное имя и доступ». Скрываем только на неоригинальном
// роутере с серым IP и без профилей: там DDNS бесполезен (серый адрес снаружи не открыть), а KeenDNS нет.
// Пока тип IP неизвестен — показываем.
func ddnsWorthShowing(profiles int, white, known, original bool) bool {
	return profiles > 0 || !known || white || original
}

func fillDDNSHooks(h *tgbot.Hooks, env *core.Env) {
	h.DDNSShow = func(ctx context.Context, profiles int) bool {
		white, known := ipWhiteKnown()
		if profiles > 0 || !known || white {
			return true
		}
		return ddnsWorthShowing(profiles, white, known, ddnsOriginal(env))
	}
	h.DDNSList = func(ctx context.Context) ([]tgbot.DDNSProfile, error) {
		list, err := ddnsLoad(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]tgbot.DDNSProfile, 0, len(list))
		for _, d := range list {
			out = append(out, tgbot.DDNSProfile{Name: d.Name, Provider: d.Provider, Domain: d.Domain, Status: d.Status, Enabled: d.Enabled, Ifaces: d.Interfaces})
		}
		return out, nil
	}
	h.DDNSToggle = func(ctx context.Context, name string, on bool) error {
		d, err := ddnsFind(ctx, name)
		if err != nil {
			return err
		}
		if !on {
			if len(d.Interfaces) == 0 {
				return nil
			}
			var cmds []string
			for _, i := range d.Interfaces {
				c, err := netrules.BindDDNSCmds(name, i, false)
				if err != nil {
					return err
				}
				cmds = append(cmds, c[:len(c)-1]...)
			}
			return ddnsApply(ctx, "off", append(cmds, "system configuration save"), "")
		}
		cmds, err := netrules.BindDDNSCmds(name, ddnsWAN(ctx, env), true)
		if err != nil {
			return err
		}
		return ddnsApply(ctx, "on", cmds, "")
	}
	h.DDNSUpdate = func(ctx context.Context, name string) error {
		d, err := ddnsFind(ctx, name)
		if err != nil {
			return err
		}
		iface := ""
		if len(d.Interfaces) > 0 {
			iface = d.Interfaces[0]
		}
		cmds, err := netrules.UpdateDDNSCmds(iface, false)
		if err != nil {
			return err
		}
		return ddnsApply(ctx, "update", cmds, "")
	}
	h.DDNSDelete = func(ctx context.Context, name string) error {
		d, err := ddnsFind(ctx, name)
		if err != nil {
			return err
		}
		cmds, err := netrules.DeleteDDNSCmds(name, d.Interfaces)
		if err != nil {
			return err
		}
		return ddnsApply(ctx, "delete", cmds, "")
	}
	h.DDNSAdd = func(ctx context.Context, p tgbot.DDNSNew) (string, error) {
		name := netrules.DDNSProfileName(p.Domain)
		if list, err := ddnsLoad(ctx); err == nil {
			for _, d := range list {
				if d.Name == name {
					return "", fmt.Errorf("профиль «%s» уже есть — удалите его или выберите другой домен", name)
				}
			}
		}
		cmds, err := netrules.AddDDNSCmds(netrules.DDNSNew{Name: name, Type: p.Type, Domain: p.Domain, Username: p.Username, Password: p.Password, URL: p.URL},
			ddnsWAN(ctx, env))
		if err != nil {
			return "", err
		}
		return name, ddnsApply(ctx, "add", cmds, p.Password)
	}
}
