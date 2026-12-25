// Package core: реестр модулей. Каждый модуль регистрируется в init()
// и может быть исключён из сборки build-тегом (например -tags no_warp).
package core

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/config"
)

// Env — общее окружение, передаваемое модулям.
type Env struct {
	Cfg *config.Config
	Out io.Writer
	UI  UI   // интерактив: CLIUI, Telegram или NoUI
	TG  bool // команда выполняется из Telegram-бота: вывод не обрезаем, бот сам разобьёт на страницы
	// Progress — «живой» статус долгой команды: бот заменяет им текст своего сообщения (nil в CLI и тестах).
	Progress func(text string)
	// Screen — сообщение бота, в котором идёт команда: его можно обновлять вместе с кнопками и позже, уже после
	// завершения команды (фоновые повторы, перезапуск демона). nil в CLI.
	Screen Screen
	// Flags — служебные пометки результата для бота (nil в CLI).
	Flags *OutFlags
	// SendFile отправляет файл с диска в чат Telegram (потоково, без загрузки в RAM). nil в CLI.
	SendFile func(ctx context.Context, path, caption string) error
}

// OutFlags: команда сообщает боту, как показывать её вывод.
type OutFlags struct {
	HTML    bool        // вывод — HTML (каждая строка самодостаточна, значения экранированы)
	Buttons [][2]string // доп. кнопки под результатом: {подпись, callback_data}
	// OwnScreen — команда сама показывает результат в сообщении бота (с нужными кнопками); бот не заменяет его своим итогом.
	OwnScreen bool
	Log       bool // вывод — журнал операции/системы (свежее внизу): длинный вывод открывается с последней страницы
}

// SetLog помечает вывод как журнал (в Telegram длинный вывод откроется с последней страницы).
func (e *Env) SetLog() {
	if e.Flags != nil {
		e.Flags.Log = true
	}
}

// SetHTML помечает вывод как HTML (только в Telegram).
func (e *Env) SetHTML() {
	if e.Flags != nil {
		e.Flags.HTML = true
	}
}

// AddButton добавляет кнопку под результатом (только в Telegram).
func (e *Env) AddButton(label, data string) {
	if e.Flags != nil {
		e.Flags.Buttons = append(e.Flags.Buttons, [2]string{label, data})
	}
}

// Input описывает команду, которой нужен текстовый аргумент: бот спросит его сообщением.
type Input struct {
	Prompt string   // «Пришлите путь, например show/ip/hotspot»
	Quick  []string // быстрые варианты кнопками (значения аргумента)
}

// Command — подкоманда CLI (и команда Telegram-бота, если TG=true).
type Command struct {
	Name  string
	Help  string
	TG    bool   // доступна из Telegram-бота
	Admin bool   // опасная операция: требует подтверждения
	Menu  string // раздел меню бота (кнопка), пусто = только через /команду
	Label string // короткая подпись кнопки в боте (без синтаксиса команд и пометок вида [cli-doc]); пусто = Help
	Warn  string // предупреждение под вопросом подтверждения (для Admin-команд)
	Raw   bool   // понимает аргумент --raw (сырой ответ); бот добавит кнопку «Сырой ответ»
	Input *Input // нужен текстовый аргумент: бот попросит прислать его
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
		ok, err := env.UI.Confirm(ctx, ConfirmText(c), c.Name)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCancelled
		}
	}
	return c.Run(ctx, env, args)
}

// Title — человеческое название команды для текстов пользователю: Label, иначе Help без
// пометок в квадратных скобках и без «хвоста» с синтаксисом после двоеточия.
func (c Command) Title() string {
	t := c.Label
	if t == "" {
		t = c.Help
		if i := strings.Index(t, " ["); i > 0 {
			t = t[:i]
		}
		if i := strings.Index(t, ":"); i > 0 {
			t = t[:i]
		}
	}
	return strings.TrimSpace(t)
}

// ConfirmText — текст вопроса подтверждения для пользователя (без синтаксиса команд).
func ConfirmText(c *Command) string {
	t := "⚠️ Подтвердите действие: " + c.Title()
	if c.Warn != "" {
		t += "\n\n" + c.Warn
	}
	return t
}

// Screen — сообщение Telegram, закреплённое за долгой операцией.
type Screen interface {
	// Update заменяет текст и кнопки сообщения (кнопки — ряды {подпись, callback}).
	Update(text string, buttons [][][2]string)
	// Ref — чат и id сообщения (для сохранения между перезапусками демона).
	Ref() (chat, msg int64)
}
