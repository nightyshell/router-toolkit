// Package tgapi: минимальный клиент Telegram Bot API (без внешних библиотек).
// Transport — «как команда доходит до Telegram». Сейчас единственная реализация —
// Client (прямой вызов api.telegram.org своим ботом пользователя). Режим
// «общий бот + relay» позже должен быть другой реализацией Transport
// (см. docs/ARCHITECTURE.md), не меняя вызывающий код.
package tgapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Transport — один вызов метода Bot API.
type Transport interface {
	Call(ctx context.Context, method string, params url.Values, out any) error
}

type Client struct {
	Token string
	Base  string       // по умолчанию https://api.telegram.org
	HC    *http.Client // по умолчанию клиент с таймаутом 70 с
}

var ErrConflict = errors.New("telegram: конфликт getUpdates (webhook или другой процесс опрашивает того же бота)")

// Scrub убирает токен из текста ошибки (url.Error содержит полный URL с токеном).
func Scrub(token string, err error) error {
	if err == nil || token == "" {
		return err
	}
	s := err.Error()
	if !strings.Contains(s, token) {
		return err
	}
	return errors.New(strings.ReplaceAll(s, token, "***"))
}

func (c *Client) Call(ctx context.Context, method string, params url.Values, out any) error {
	base := c.Base
	if base == "" {
		base = "https://api.telegram.org"
	}
	hc := c.HC
	if hc == nil {
		hc = &http.Client{Timeout: 70 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/bot"+c.Token+"/"+method, strings.NewReader(params.Encode()))
	if err != nil {
		return Scrub(c.Token, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return Scrub(c.Token, err)
	}
	defer resp.Body.Close()
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		ErrorCode   int             `json:"error_code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env); err != nil {
		return Scrub(c.Token, fmt.Errorf("telegram: HTTP %d: %w", resp.StatusCode, err))
	}
	if !env.OK {
		if env.ErrorCode == 409 {
			return fmt.Errorf("%w: %s", ErrConflict, env.Description)
		}
		return fmt.Errorf("telegram: %s (код %d)", env.Description, env.ErrorCode)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

type User struct {
	ID       int64  `json:"id"`
	IsBot    bool   `json:"is_bot"`
	Username string `json:"username"`
	Name     string `json:"first_name"`
}

type Message struct {
	MessageID int64 `json:"message_id"`
	From      User  `json:"from"`
	Chat      struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text string `json:"text"`
}

type Update struct {
	UpdateID int64    `json:"update_id"`
	Message  *Message `json:"message"`
}

func GetMe(ctx context.Context, t Transport) (User, error) {
	var u User
	err := t.Call(ctx, "getMe", url.Values{}, &u)
	return u, err
}

func SendMessage(ctx context.Context, t Transport, chat int64, text string) error {
	return t.Call(ctx, "sendMessage", url.Values{"chat_id": {strconv.FormatInt(chat, 10)}, "text": {text}}, nil)
}

func GetUpdates(ctx context.Context, t Transport, offset int64, timeoutSec int) ([]Update, error) {
	var ups []Update
	err := t.Call(ctx, "getUpdates", url.Values{
		"offset": {strconv.FormatInt(offset, 10)}, "timeout": {strconv.Itoa(timeoutSec)},
		"allowed_updates": {`["message"]`},
	}, &ups)
	return ups, err
}

func DeleteWebhook(ctx context.Context, t Transport) error {
	return t.Call(ctx, "deleteWebhook", url.Values{}, nil)
}
