//go:build !no_tgbot

package main

import (
	"context"
	"errors"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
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
		safe.Go("mod_tgbot", func() { restoreAccessesHook(env) }) // бота нет — просто поднимаем сохранённые туннели
		return nil
	}
	b, err := newBot(ctx, env)
	if err != nil {
		return err
	}
	startMonitor(ctx, env, b)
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
	b.RoutesFn = func(c context.Context) []netx.Route { return tgRoutes(c, env) }
	b.Status = func(c context.Context) string { return statusText(c, env, b.Route()) }
	SetBotEditor(func(chat, msg int64, text string, btns [][][2]string) {
		if !b.InWindow(chat, msg) { // окно меню правится только через ShowRoute — чужой экран не затираем
			b.EditDetached(chat, msg, text, btns, false)
		}
	})
	setDebugBot(func(chat, msg int64, text string, btns [][][2]string) int64 {
		return b.EditDetached(chat, msg, text, btns, true)
	}, func(t string) map[int64]int64 {
		ids, err := b.NotifyMsgs(context.Background(), t)
		if err != nil {
			log.Printf("отладка: уведомление о входе не доставлено: %v", err)
		}
		return ids
	}, func(ids map[int64]int64, t string) {
		if err := b.NotifyEdit(context.Background(), ids, t); err != nil {
			log.Printf("отладка: уведомление о входе не обновлено: %v", err)
		}
	})
	SetBotEditorHTML(func(chat, msg int64, text string, btns [][][2]string) {
		if b.InWindow(chat, msg) {
			return
		}
		b.EditDetachedHTML(chat, msg, text, btns, false)
	})
	setNoticeSender(func(chat int64, key, route, t string) {
		b.PostNotice(context.Background(), chat, key, route, t)
	}, func(chat int64, route, t string, btns [][][2]string) {
		b.ShowRoute(context.Background(), chat, route, t, true, btns)
	})
	b.OnReady = func(route string) {
		writeReady(env, route)
		reportUpdateResult(env, b)
		restoreOnce.Do(func() { go restoreAccessesHook(env) })
	}
	b.Hooks = botHooks(env, b.Route)
	b.StatePath = env.Cfg.Str("state.bot_file", filepath.Join(runDir, "rtk-bot-state.json"))
	return b, nil
}

var restoreOnce sync.Once
