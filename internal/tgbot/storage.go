package tgbot

import (
	"bytes"
	"context"
	"html"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// Раздел «💾 Накопители и USB» — экраны рисует cmd/rtk (Hooks.StorageView), бот показывает их в одном окне
// с баннером и «хлебными крошками»; действия (sa:…) — только владелец, долгие — с экраном «⏳».

const storageLogMax = 1200 // рун журнала действия на экране результата

// storageScreen показывает экран path; note — HTML строки результата над ним.
func (b *Bot) storageScreen(ctx context.Context, chat, msg int64, path, note string) int64 {
	h, rows := b.Hooks.StorageView(ctx, path)
	if note != "" {
		first, rest, _ := strings.Cut(h, "\n")
		h = first + "\n\n" + note + "\n" + rest
	}
	route := "m:" + menu.Storage
	if path != "" {
		route = "sv:" + path
	}
	return b.renderView(ctx, chat, msg, route, view{h, true, toRows(rows)})
}

// storageAct — действие act (например «um:sda1»): ⏳ в окне, выполнение, результат над экраном возврата.
func (b *Bot) storageAct(ctx context.Context, chat, msg int64, act string) {
	if b.Hooks.StorageAct == nil || b.Hooks.StorageView == nil {
		return
	}
	if !b.isOwner(chat) {
		b.storageScreen(ctx, chat, msg, "", "🔒 Управлять накопителями может только владелец бота.")
		return
	}
	crumb := html.EscapeString(menu.Breadcrumb(menu.Storage))
	id := b.renderView(ctx, chat, msg, "sa:", view{crumb + "\n\n⏳ Выполняю… Это может занять до нескольких минут.", true, nil})
	if id > 0 {
		msg = id
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				b.storageScreen(ctx, chat, msg, "", "❌ Внутренняя ошибка действия.")
			}
		}()
		var out bytes.Buffer
		back, err := b.Hooks.StorageAct(ctx, act, &out)
		note := "✅ Готово."
		if err != nil {
			note = "❌ " + html.EscapeString(textx.TruncRunes(err.Error(), 400))
		}
		if log := strings.TrimSpace(out.String()); log != "" {
			r := []rune(log)
			if len(r) > storageLogMax {
				log = "…" + string(r[len(r)-storageLogMax:])
			}
			note += "\n<blockquote expandable>" + html.EscapeString(log) + "</blockquote>"
		}
		b.storageScreen(ctx, chat, msg, back, note)
	}()
}
