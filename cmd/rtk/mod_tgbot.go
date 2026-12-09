//go:build !no_tgbot

package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/tgbot"
)

type tgMod struct{}

func init() { core.Register(tgMod{}) }

func (tgMod) Name() string { return "bot" }

func (tgMod) Commands() []core.Command {
	return []core.Command{
		{Name: "run", Help: "запустить бота в переднем плане (отладка)", Run: func(ctx context.Context, env *core.Env, _ []string) error {
			b, err := newBot(ctx, env)
			if err != nil {
				return err
			}
			return b.Run(ctx)
		}},
	}
}

func (tgMod) Start(ctx context.Context, env *core.Env) error {
	if !env.Cfg.Bool("bot.enabled", false) {
		return nil
	}
	b, err := newBot(ctx, env)
	if err != nil {
		return err
	}
	return b.Run(ctx)
}

func newBot(ctx context.Context, env *core.Env) (*tgbot.Bot, error) {
	tok := env.Cfg.Str("bot.token", "")
	if tok == "" {
		return nil, errors.New("bot.token не задан")
	}
	allowed := map[int64]bool{}
	for _, s := range env.Cfg.List("bot.allowed_users", nil) {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil {
			allowed[id] = true
		}
	}
	if len(allowed) == 0 {
		return nil, errors.New("bot.allowed_users пуст — бот не будет принимать команды ни от кого")
	}
	b := &tgbot.Bot{Token: tok, Allowed: allowed, Routes: tgRoutes(ctx, env), Env: env}
	b.Status = func(c context.Context) string { return statusText(c, env, b.Route()) }
	b.OnReady = func(route string) { writeReady(env, route) }
	b.Hooks = botHooks(env)
	return b, nil
}

// readyFile — отметка «демон опрашивает Telegram»; по ней rtk setup проверяет запуск.
func readyFile(env *core.Env) string {
	return env.Cfg.Str("state.ready_file", "/opt/var/run/rtk-bot.ready")
}

func writeReady(env *core.Env, route string) {
	p := readyFile(env)
	if err := os.WriteFile(p, []byte(route+"\n"), 0o644); err != nil {
		log.Printf("ready-файл %s: %v", p, err)
	}
}

// readReady: маршрут и признак «отметка свежее since» (since нулевое — любая).
func readReady(env *core.Env, since time.Time) (string, bool) {
	p := readyFile(env)
	st, err := os.Stat(p)
	if err != nil || st.ModTime().Before(since) {
		return "", false
	}
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b)), true
}
