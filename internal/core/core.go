// Package core: реестр модулей. Каждый модуль регистрируется в init()
// и может быть исключён из сборки build-тегом (например -tags no_warp).
package core

import (
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/OWNER/router-toolkit/internal/config"
)

// Env — общее окружение, передаваемое модулям.
type Env struct {
	Cfg *config.Config
	Out io.Writer
	UI  UI   // интерактив: CLIUI, Telegram или NoUI
	TG  bool // команда выполняется из Telegram-бота: вывод не обрезаем, бот сам разобьёт на страницы
}

// Command — подкоманда CLI (и команда Telegram-бота, если TG=true).
type Command struct {
	Name  string
	Help  string
	TG    bool   // доступна из Telegram-бота
	Admin bool   // опасная операция: требует подтверждения
	Menu  string // раздел меню бота (кнопка), пусто = только через /команду
	Label string // короткая подпись кнопки в боте (без синтаксиса команд и пометок вида [cli-doc]); пусто = Help
	Run   func(ctx context.Context, env *Env, args []string) error
}

// Module — блок функциональности.
type Module interface {
	Name() string
	Commands() []Command
	// Start запускает фоновую часть модуля в режиме daemon (может вернуть nil сразу).
	Start(ctx context.Context, env *Env) error
}

var modules = map[string]Module{}

func Register(m Module) {
	if _, dup := modules[m.Name()]; dup {
		panic("duplicate module " + m.Name())
	}
	modules[m.Name()] = m
}

func Modules() []Module {
	out := make([]Module, 0, len(modules))
	for _, m := range modules {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Find ищет команду "module cmd" либо "cmd" (если имя уникально).
func Find(mod, cmd string) (*Command, error) {
	m, ok := modules[mod]
	if !ok {
		return nil, fmt.Errorf("неизвестный модуль %q", mod)
	}
	for _, c := range m.Commands() {
		if c.Name == cmd {
			c := c
			return &c, nil
		}
	}
	return nil, fmt.Errorf("в модуле %s нет команды %q", mod, cmd)
}

// Exec — единая точка запуска команды из CLI и Telegram:
// для Admin-команд сначала обязательное подтверждение через UI.
func Exec(ctx context.Context, env *Env, c *Command, args []string) error {
	if c.Admin {
		ok, err := env.UI.Confirm(ctx, "⚠️ Опасная операция: "+c.Help, c.Name)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCancelled
		}
	}
	return c.Run(ctx, env, args)
}
