//go:build !no_tgbot

package main

import (
	"context"
	"errors"
	"strconv"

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
	return &tgbot.Bot{Token: tok, Allowed: allowed, Routes: tgRoutes(ctx, env), Env: env}, nil
}
