//go:build !no_router

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/render"
)

// formatFeature: красивый вид ответа RCI для Telegram (HTML). ok=false — формат не распознан,
// покажется общий текст «ключ: значение».
func formatFeature(id string, raw []byte, a []string, env *core.Env) (string, bool) {
	var h string
	switch id {
	case "version":
		h = render.Version(raw)
		env.AddButton("📦 Компоненты прошивки", "c:router_components")
	case "system":
		h = render.System(raw)
	case "processes":
		all := hasArg(a, "--all", "all")
		h = render.Processes(raw, all)
		if !all && len(render.ParseProcesses(raw)) > 15 {
			env.AddButton("📋 Все процессы", "cx:router_processes --all")
		}
	case "ifaces":
		if i := firstPlain(a); i != "" {
			h = render.IfaceCard(raw, i)
			env.AddButton("◀ К интерфейсам", "c:router_ifaces")
			break
		}
		h = render.Ifaces(raw)
		n := 0
		for _, f := range render.ParseIfaces(raw) {
			if len("cx:router_ifaces ")+len(f.ID) > 64 || n >= 24 {
				continue
			}
			env.AddButton(shortIfaceBtn(f), "cx:router_ifaces "+f.ID)
			n++
		}
	case "wans":
		h = render.Wans(raw)
	case "internet":
		h = render.Internet(raw)
	case "routes":
		h = render.Routes(raw)
	case "clients":
		h = render.Clients(raw)
	case "dhcp":
		h = render.DHCP(raw)
	case "wifi":
		h = render.WifiClients(raw)
	case "nat":
		h = render.NAT(raw)
	case "upnp":
		h = render.UPnP(raw)
	case "usb":
		h = render.USB(raw)
	default:
		return "", false
	}
	return h, h != ""
}

func shortIfaceBtn(f render.Iface) string {
	icon := "⚪️"
	if f.Up {
		icon = "🟢"
	}
	t := f.Title
	if r := []rune(t); len(r) > 18 {
		t = string(r[:18])
	}
	return icon + " " + t
}

func firstPlain(a []string) string {
	for _, x := range a {
		if !strings.HasPrefix(x, "-") {
			return x
		}
	}
	return ""
}

// cmdFWCheck: прошивку из бота не обновляем; показываем версию и признаки обновлений компонентов.
func cmdFWCheck(ctx context.Context, env *core.Env) error {
	r := keenetic.New()
	if raw, err := r.Raw("show/version"); err == nil {
		v := render.ParseVersion(raw)
		fmt.Fprintf(env.Out, "Сейчас: %s, прошивка %s\n", firstStr(v.Model, "роутер"), firstStr(v.Fw(), "?"))
		if v.Sandbox != "" {
			fmt.Fprintf(env.Out, "Канал обновлений: %s\n", v.Sandbox)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	raw, _, _ := r.Components(cctx)
	upd := 0
	var names []string
	for _, c := range keenetic.ParseComponents(raw) {
		if c.Installed != "" && c.Version != "" && c.Installed != c.Version {
			upd++
			names = append(names, c.ID)
		}
	}
	switch {
	case len(raw) == 0:
		fmt.Fprintln(env.Out, "Список компонентов получить не удалось, проверить обновления не получилось.")
	case upd == 0:
		fmt.Fprintln(env.Out, "По списку компонентов обновлений не видно.")
	default:
		if len(names) > 8 {
			names = append(names[:8], "…")
		}
		fmt.Fprintf(env.Out, "У %d компонентов версия отличается от доступной: %s\n", upd, strings.Join(names, ", "))
	}
	fmt.Fprintln(env.Out, "\nℹ️ Сама прошивка из бота не обновляется (эта функция пока не проверена на железе). Обновить: веб-интерфейс → Система → Обновление.")
	return nil
}

func firstStr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// cmdWANReconnect: interface <WAN> down → пауза → up. На железе не проверено.
func cmdWANReconnect(ctx context.Context, env *core.Env, a []string) error {
	w, err := keenetic.New().DetectWAN(ctx, env.Cfg.Str("remote.wan_id", ""))
	if err != nil || w.ID == "" {
		return errors.New("не удалось определить текущий WAN")
	}
	if strings.ContainsAny(w.ID, " ;\"'\\n") {
		return errors.New("странное имя WAN-интерфейса, отказываюсь")
	}
	fmt.Fprintf(env.Out, "Переподключаю %s…\n", w.ID)
	if out, err := keenetic.Ndmc(ctx, "interface "+w.ID+" down"); err != nil {
		return fmt.Errorf("не удалось отключить: %v %s", err, out)
	}
	time.Sleep(3 * time.Second)
	if out, err := keenetic.Ndmc(context.Background(), "interface "+w.ID+" up"); err != nil {
		return fmt.Errorf("WAN отключён, но включить не удалось: %v %s", err, out)
	}
	fmt.Fprintln(env.Out, "✅ Команды отправлены. Подключение поднимется через несколько секунд.")
	return nil
}
