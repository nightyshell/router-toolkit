//go:build !no_router

package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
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
			Name: f.ID, Help: f.Title + " [" + string(f.Ev) + "]", Label: f.Label, TG: true, Admin: f.Danger, Menu: f.Menu, Warn: f.Warn,
			Raw: f.Path != "" || f.Custom == "components",
			Run: func(ctx context.Context, env *core.Env, a []string) error { return runFeature(ctx, env, f, a) },
		})
	}
	cmds = append(cmds,
		core.Command{Name: "wan", Help: "текущий WAN: id, Linux-имя, адрес; --debug — кандидаты и очки", Label: "Какой WAN сейчас", TG: true, Menu: keenetic.MenuNet, Run: cmdWAN},
		core.Command{Name: "wan_reconnect", Help: "переподключить WAN: interface <id> down/up", Label: "Переподключить WAN", TG: true, Admin: true, Menu: keenetic.MenuNet,
			Warn: "Интернет пропадёт на несколько секунд. Если бот выходит в Telegram через этот WAN, он тоже пропадёт и вернётся сам.", Run: cmdWANReconnect},
		core.Command{Name: "raw", Help: "CLI, отладка: raw <GET|POST|DELETE> <путь> [json] — сырой ответ RCI", Run: cmdRaw},
		core.Command{Name: "rawget", Help: "сырой ответ RCI (только чтение): rawget show/<путь>", Label: "Сырой ответ RCI", TG: true, Menu: keenetic.MenuAdvanced, Run: cmdRawGet,
			Input: &core.Input{Prompt: "Пришлите путь, например show/ip/hotspot", Quick: []string{"show/ip/hotspot", "show/interface", "show/ip/route", "show/version", "show/system", "show/ip/dhcp/bindings", "show/internet/status"}}},
		core.Command{Name: "ndmcraw", Help: "CLI, отладка: ndmcraw show <...> — сырой вывод ndmc (только show)", Run: cmdNdmcRaw},
	)
	cmds = append(cmds, core.Command{Name: "probe", Help: "проверить, какие функции реально отвечают на этом роутере", Label: "Что отвечает на роутере", TG: true, Menu: keenetic.MenuAdvanced, Run: cmdProbe})
	return cmds
}

func hasArg(a []string, names ...string) bool {
	for _, x := range a {
		for _, n := range names {
			if x == n {
				return true
			}
		}
	}
	return false
}

func runFeature(ctx context.Context, env *core.Env, f keenetic.Feature, a []string) error {
	switch f.Custom {
	case "events":
		lines, _, tried := keenetic.New().LogLines(ctx, 400)
		if len(lines) == 0 {
			for _, t := range tried {
				fmt.Fprintln(env.Out, t)
			}
			return errors.New("журнал получить не удалось")
		}
		ev := keenetic.Important(lines, 25)
		if len(ev) == 0 {
			fmt.Fprintf(env.Out, "✅ В последних %d записях журнала ошибок и важных событий нет.\n", len(lines))
			return nil
		}
		fmt.Fprintf(env.Out, "Важные события (последние %d из %d записей журнала):\n\n", len(ev), len(lines))
		for _, l := range ev {
			fmt.Fprintln(env.Out, "• "+textx.TruncRunes(l, 200))
		}
		return nil
	case "fwcheck":
		return cmdFWCheck(ctx, env)
	case "log":
		n := 50
		if len(a) > 0 {
			fmt.Sscan(a[0], &n)
		}
		lines, via, tried := keenetic.New().LogLines(ctx, n)
		if len(lines) == 0 {
			for _, t := range tried {
				fmt.Fprintln(env.Out, t)
			}
			return errors.New("ни один способ не вернул журнал (см. выше); для отладки: rtk router raw POST show/log '{\"once\":true,\"max-lines\":5}'")
		}
		// в Telegram помещается ~4000 символов: берём хвост
		txt := strings.Join(lines, "\n")
		if len(txt) > 3300 && !env.TG {
			txt = "…\n" + txt[len(txt)-3300:]
		}
		fmt.Fprintf(env.Out, "%s\n\n(способ: %s)\n", txt, via)
		return nil
	case "components":
		rawMode := false
		for _, x := range a {
			if x == "--raw" || x == "raw" {
				rawMode = true
			}
		}
		raw, via, tried := keenetic.New().Components(ctx)
		if len(raw) == 0 {
			for _, t := range tried {
				fmt.Fprintln(env.Out, t)
			}
			return errors.New("список компонентов получить не удалось")
		}
		var body string
		if rawMode {
			body = string(raw)
		} else {
			lim := 3500
			if env.TG {
				lim = 0
			}
			body = keenetic.FormatComponents(raw, lim)
		}
		fmt.Fprintf(env.Out, "%s\n\n(способ: %s)\n", body, via)
		return nil
	}
	if f.Path != "" {
		raw, err := keenetic.New().Raw(f.Path)
		if err != nil {
			return fmt.Errorf("%s: RCI не ответил (%v). Возможно, в этой сборке функции нет", f.Title, err)
		}
		lim := 3500
		if env.TG {
			lim = 0
		}
		if !hasArg(a, "--raw", "raw") && env.TG {
			if h, ok := formatFeature(f.ID, raw, a, env); ok {
				env.SetHTML()
				fmt.Fprintln(env.Out, h)
				return nil
			}
		}
		fmt.Fprintln(env.Out, keenetic.Pretty(raw, lim))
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
	if err != nil {
		fmt.Fprintln(env.Out, out)
		return err
	}
	switch f.ID {
	case "save":
		fmt.Fprintln(env.Out, "✅ Настройки сохранены")
		return nil
	case "reboot":
		fmt.Fprintln(env.Out, "🔄 Команда перезагрузки отправлена. Роутер вернётся примерно через 2 минуты.")
		return nil
	}
	if out != "" {
		fmt.Fprintln(env.Out, out)
	} else {
		fmt.Fprintln(env.Out, "✅ Готово")
	}
	return nil
}

// cmdProbe — опрос всех путей чтения; результат показывает, что работает в этой сборке.
func cmdProbe(ctx context.Context, env *core.Env, _ []string) error {
	r := keenetic.New()
	for _, f := range keenetic.Features {
		if f.Custom == "log" {
			lines, via, tried := r.LogLines(ctx, 5)
			fmt.Fprintf(env.Out, "%s %-12s журнал: сработал %q (%d строк)\n", okMark(len(lines) > 0), f.ID, via, len(lines))
			for _, t := range tried {
				fmt.Fprintln(env.Out, "      ", t)
			}
			continue
		}
		if f.Custom == "components" {
			out, via, tried := r.Components(ctx)
			fmt.Fprintf(env.Out, "%s %-12s компоненты: сработал %q (%d байт)\n", okMark(len(out) > 0), f.ID, via, len(out))
			for _, t := range tried {
				fmt.Fprintln(env.Out, "      ", t)
			}
			continue
		}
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

func okMark(ok bool) string {
	if ok {
		return "✅"
	}
	return "❌"
}

func cmdWAN(ctx context.Context, env *core.Env, a []string) error {
	debug := false
	id := env.Cfg.Str("remote.wan_id", "")
	for _, x := range a {
		if x == "--debug" || x == "debug" {
			debug = true
			continue
		}
		if !strings.HasPrefix(x, "-") && id == env.Cfg.Str("remote.wan_id", "") {
			id = x
		}
	}
	d, err := keenetic.New().ExplainWAN(ctx, id)
	if debug {
		fmt.Fprintln(env.Out, d.DebugString())
		return err
	}
	if err != nil {
		if d.DebugString() != "" {
			fmt.Fprintln(env.Out, d.DebugString())
		}
		return err
	}
	fmt.Fprintln(env.Out, d.Chosen)
	return nil
}

// cmdRaw: сырой запрос для отладки. Только из консоли (не из Telegram).
func cmdRaw(ctx context.Context, env *core.Env, a []string) error {
	if len(a) < 2 {
		return errors.New("использование: raw <GET|POST|DELETE> <путь> [json]")
	}
	var body []byte
	if len(a) > 2 {
		body = []byte(strings.Join(a[2:], " "))
	}
	code, b, err := keenetic.New().Do(ctx, strings.ToUpper(a[0]), a[1], body)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Out, "HTTP %d, %d байт\n%s\n", code, len(b), b)
	return nil
}

// cmdRawGet: только GET по show/... — безопасно для Telegram.
func cmdRawGet(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 || !strings.HasPrefix(a[0], "show/") || strings.Contains(a[0], "..") {
		return errors.New("путь должен начинаться с show/, например: show/ip/hotspot")
	}
	code, b, err := keenetic.New().Do(ctx, "GET", a[0], nil)
	if err != nil {
		return err
	}
	s := string(b)
	if len(s) > 3500 && !env.TG {
		s = textx.TruncBytes(s, 3500, "\n…(обрезано)")
	}
	fmt.Fprintf(env.Out, "HTTP %d, %d байт\n%s\n", code, len(b), s)
	return nil
}

func cmdNdmcRaw(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 || a[0] != "show" {
		return errors.New("разрешены только команды show: ndmcraw show log 10 once")
	}
	out, err := keenetic.Ndmc(ctx, strings.Join(a, " "))
	fmt.Fprintln(env.Out, out)
	return err
}
