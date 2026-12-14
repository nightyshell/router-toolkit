package main

import (
	"bufio"
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/setup"
	"github.com/nightyshell/router-toolkit/internal/tgapi"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
)

// setupNet: цепочка маршрутов до Telegram для setup (та же, что использует бот).
type setupNet struct {
	ctx    context.Context
	env    *core.Env
	extras []string
	hc     *http.Client
}

func (n *setupNet) use(ctx context.Context, r netx.Route) bool {
	hc, err := netx.HTTPClient(r, 70*time.Second)
	if err != nil {
		return false
	}
	n.hc = hc
	return true
}

func (n *setupNet) Check(ctx context.Context) (bool, string) {
	routes := tgRoutes(ctx, n.env)
	for _, e := range n.extras {
		routes = append(routes, netx.Route(e))
	}
	r, probes := tgcheck.Select(ctx, routes)
	var sb strings.Builder
	for _, p := range probes {
		fmt.Fprintf(&sb, "  %s\n", p)
	}
	if r == "" || !n.use(ctx, r) {
		return false, strings.TrimRight(sb.String(), "\n")
	}
	return true, "Маршрут: " + string(r)
}

func (n *setupNet) AddRoute(ctx context.Context, route string) (bool, string) {
	if !(strings.HasPrefix(route, "iface:") || strings.HasPrefix(route, "socks5://") || strings.HasPrefix(route, "http://")) {
		return false, "Формат: iface:<имя>, socks5://хост:порт или http://хост:порт"
	}
	p := tgcheck.ProbeRoute(ctx, netx.Route(route))
	if !p.OK || !n.use(ctx, netx.Route(route)) {
		return false, "  " + p.String()
	}
	n.extras = append(n.extras, route)
	return true, "  " + p.String()
}

func (n *setupNet) Extras() []string { return n.extras }

func (n *setupNet) Transport(token string) tgapi.Transport {
	return &tgapi.Client{Token: token, HC: n.hc}
}

func routerHostname(ctx context.Context) string {
	var m map[string]any
	if err := keenetic.New().Get("show/system", &m); err == nil {
		if h, _ := m["hostname"].(string); h != "" {
			return h
		}
	}
	h, _ := os.Hostname()
	return h
}

// runSetup — `rtk setup [--reset [--yes]] [--status]`.
func runSetup(ctx context.Context, env *core.Env, args []string) error {
	var reset, status, yes, rename bool
	var renameArg string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--rename":
			rename = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				renameArg = args[i+1]
				i++
			}
		case "--reset":
			reset = true
		case "--status":
			status = true
		case "--yes", "-y":
			yes = true
		case "-h", "--help", "help":
			fmt.Println("rtk setup            интерактивная настройка Telegram-бота (повторный запуск безопасен)")
			fmt.Println("rtk setup --status   показать текущую настройку (без сети, токен скрыт)")
			fmt.Println("rtk setup --reset    стереть токен и привязку (спросит подтверждение; --yes — без вопроса)")
			fmt.Println("rtk setup --rename [имя]  сменить имя роутера (с подтверждением)")
			return nil
		default:
			return fmt.Errorf("неизвестный аргумент %q (см. rtk setup --help)", a)
		}
	}
	in := bufio.NewReader(os.Stdin)
	svc := setup.InitD{}
	if env.Cfg.Path != config.DefaultPath {
		svc.Args = []string{"-c", env.Cfg.Path}
	}
	s := &setup.Setup{
		Cfg: env.Cfg, In: in, Out: os.Stdout, Version: version,
		Net: &setupNet{env: env}, Svc: svc,
		Hostname:  routerHostname,
		ReadyFile: readyFile(env),
		PollSec:   25,
		Secret:    func() (string, bool, error) { return setup.ReadSecret(os.Stdin, in) },
		Ready:     func(since time.Time) (string, bool) { return readReady(env, since) },
		Status:    func(c context.Context) string { return statusText(c, env, "") },
	}
	switch {
	case rename:
		setup.DrainStdin(os.Stdin)
		return s.Rename(ctx, renameArg)
	case status:
		s.PrintStatus(ctx)
		return nil
	case reset:
		return s.Reset(ctx, yes)
	}
	// Ctrl-C: вернуть демон, остановленный на время настройки (чтение stdin ctx не прерывает).
	setup.OnInterrupt = func() { s.Cleanup(context.Background()) }
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer safe.Recover("rtk/mod_setup")
		select {
		case <-ctx.Done():
			s.Cleanup(context.Background())
			fmt.Fprintln(os.Stderr, "\nпрервано")
			os.Exit(130)
		case <-done:
		}
	}()
	setup.DrainStdin(os.Stdin)
	return s.Run(ctx)
}
