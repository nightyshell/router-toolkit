package tgbot

import (
	"bytes"
	"context"
	"strconv"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

// Карточки раздела «📊 Статус» (как в веб-интерфейсе KeeneticOS): 🖥 Системный монитор, 📈 Монитор трафика,
// 📶 Монитор Wi-Fi. Только чтение; данные — Hooks.Monitor.

const (
	monTrafTop = 5
	monWifiTop = 8
	monMoreBy  = 10
	monMax     = 60
)

func monBtn(page, mode string, n int) string {
	return "w:mon:" + page + ":" + mode + ":" + strconv.Itoa(n)
}

func (b *Bot) monitorScreen(ctx context.Context, chat, msg int64, page, mode string, limit int) {
	sec := menu.MonitorSection(page)
	if sec == "" || b.Hooks.Monitor == nil {
		return
	}
	if page == "traf" && mode != "v" {
		mode = "s"
	}
	if limit <= 0 {
		limit = map[string]int{"traf": monTrafTop, "wifi": monWifiTop}[page]
	}
	if limit > monMax {
		limit = monMax
	}
	wait := "⏳ Собираю данные…"
	if page == "traf" && mode == "s" {
		wait = "⏳ Замеряю скорость (несколько секунд)…"
	}
	b.async(ctx, chat, msg, wait, func(c context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		text, more, err := b.Hooks.Monitor(c, page, mode, limit)
		return text, b.monitorRows(page, mode, limit, more), true, err
	})
}

func (b *Bot) monitorRows(page, mode string, limit int, more bool) [][]button {
	var rows [][]button
	refresh := button{"🔄 Обновить", monBtn(page, mode, limit)}
	switch page {
	case "traf":
		sp, vol := "⚡ По скорости", "📦 По объёму"
		if mode == "v" {
			vol = "✅ " + vol
		} else {
			sp = "✅ " + sp
		}
		rows = append(rows, []button{{sp, monBtn(page, "s", monTrafTop)}, {vol, monBtn(page, "v", monTrafTop)}})
	}
	if more {
		rows = append(rows, []button{{"⬇️ Показать ещё", monBtn(page, mode, limit+monMoreBy)}, refresh})
	} else {
		rows = append(rows, []button{refresh})
	}
	switch page {
	case "sys":
		rows = append(rows, []button{{"📟 Сводка о роутере", "status:"}})
	case "wifi":
		if b.Hooks.Wifi != nil {
			rows = append(rows, []button{{"📶 Wi-Fi: сети, пароль, QR", "wl:"}})
		}
		if b.Hooks.Devices != nil {
			rows = append(rows, []button{{"👥 Списки клиентов", "dv:"}})
		}
	case "traf":
		if b.Hooks.Devices != nil {
			rows = append(rows, []button{{"👥 Списки клиентов", "dv:"}})
		}
	}
	sec := menu.MonitorSection(page)
	for _, it := range sectionItems(sec) {
		c := it.Cmd
		rows = append(rows, []button{{ButtonLabel(&c), "c:" + it.Key}})
	}
	return append(rows, []button{{"◀️ Назад", "m:" + menu.Status}, {"🏠 Меню", "home:"}})
}
