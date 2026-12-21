package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Choice — вариант действия, который предлагается пользователю.
type Choice struct {
	ID     string
	Label  string // коротко, для кнопки
	Detail string // человеческое объяснение «что будет»
	Danger bool   // разрушительное: потребует отдельного подтверждения
	Half   bool   // кнопка в пол-ширины: две такие подряд встают в один ряд (Telegram)
}

// UI — интерактив, одинаковый для CLI и Telegram:
// модули спрашивают «вот что я вижу, как поступим?» через Choose,
// а перед разрушительными действиями обязательно вызывают Confirm.
type UI interface {
	Choose(ctx context.Context, prompt string, opts []Choice) (string, error)
	// Confirm: CLI — пользователь печатает token (например /dev/sda1),
	// Telegram — вторая кнопка «Да, выполнить <token>».
	Confirm(ctx context.Context, prompt, token string) (bool, error)
}

var ErrCancelled = errors.New("отменено пользователем")

// NoUI — неинтерактивный режим (cron, хуки): любые вопросы отклоняются.
type NoUI struct{}

func (NoUI) Choose(context.Context, string, []Choice) (string, error) {
	return "", errors.New("нужен интерактивный режим (CLI или Telegram)")
}
func (NoUI) Confirm(context.Context, string, string) (bool, error) { return false, nil }

// CLIUI — нумерованное меню в терминале.
type CLIUI struct {
	In  *bufio.Reader
	Out io.Writer
}

func NewCLIUI() *CLIUI { return &CLIUI{In: bufio.NewReader(os.Stdin), Out: os.Stdout} }

func (u *CLIUI) Choose(ctx context.Context, prompt string, opts []Choice) (string, error) {
	fmt.Fprintln(u.Out, prompt)
	for i, o := range opts {
		mark := ""
		if o.Danger {
			mark = " ⚠️"
		}
		fmt.Fprintf(u.Out, "  %d) %s%s\n", i+1, o.Label, mark)
		if o.Detail != "" {
			fmt.Fprintf(u.Out, "     %s\n", o.Detail)
		}
	}
	fmt.Fprint(u.Out, "  0) Отмена\nВыбор: ")
	line, err := u.In.ReadString('\n')
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n <= 0 || n > len(opts) {
		return "", ErrCancelled
	}
	return opts[n-1].ID, nil
}

func (u *CLIUI) Confirm(ctx context.Context, prompt, token string) (bool, error) {
	fmt.Fprintf(u.Out, "%s\nДля подтверждения введите %q: ", prompt, token)
	line, err := u.In.ReadString('\n')
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(line) == token, nil
}
