package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"context"
	"fmt"
	"strconv"
	"strings"
)

// «🛠 Доступ для отладки» («⚙️ Управление» → «👤 Пользователи и доступ»): ключи помощника и временный SSH к роутеру.

const dbgSec = menu.Access

func (b *Bot) debugRows() [][]button {
	if b.Hooks.DebugState == nil {
		return nil
	}
	lbl := "🛠 Доступ для отладки"
	if on, _ := b.Hooks.DebugState(); on {
		lbl = "🛠 Доступ для отладки: открыт"
	}
	return [][]button{{{lbl, "w:xg:"}}, {{"🔑 Ключи для отладки", "w:xk:"}}}
}

func (b *Bot) debugDenied(ctx context.Context, chat, msg int64) bool {
	if b.Hooks.DebugAllowed != nil && b.Hooks.DebugAllowed(chat) {
		return false
	}
	b.show(ctx, chat, msg, "🛠 Доступом для отладки управляет только владелец бота.", [][]button{menuBack(dbgSec)})
	return true
}

const dbgAbout = "🛠 Доступ для отладки — временный SSH к роутеру для помощника (ИИ-агента или специалиста), " +
	"которому вы доверяете. Вход только по его публичному ключу; каждый вход приходит уведомлением; " +
	"по истечении срока доступ закрывается сам, закрыть можно и кнопкой. По умолчанию выключен."

func (b *Bot) debugStep(ctx context.Context, chat, msg int64, step, arg string) {
	h := b.Hooks
	if h.DebugState == nil || b.debugDenied(ctx, chat, msg) {
		return
	}
	switch step {
	case "xg":
		if on, _ := h.DebugState(); on {
			b.show(ctx, chat, msg, "🛠 Доступ для отладки сейчас ОТКРЫТ. Адреса и кнопки управления — в отдельном сообщении сессии.",
				[][]button{{{"📨 Прислать адреса заново", "w:xgs:"}}, {{"⛔ Закрыть доступ для отладки", "w:xgc:"}},
					{{"🔑 Ключи для отладки", "w:xk:"}}, menuBack(dbgSec)})
			return
		}
		if len(h.DebugKeys()) == 0 {
			b.show(ctx, chat, msg, dbgAbout+"\n\nСначала добавьте публичный ключ помощника: попросите его прислать строку вида «ssh-ed25519 AAAA… имя».",
				[][]button{{{"🔑 Добавить ключ", "w:xka:"}}, menuBack(dbgSec)})
			return
		}
		b.show(ctx, chat, msg, dbgAbout+"\n\nНа какой срок открыть?",
			[][]button{{{"1 час", "w:xgo:1"}, {"3 часа", "w:xgo:3"}, {"До закрытия", "w:xgo:0"}},
				{{"🔑 Ключи для отладки", "w:xk:"}}, menuBack(dbgSec)})
	case "xgo":
		hours, err := strconv.Atoi(arg)
		if err != nil || (hours != 0 && hours != 1 && hours != 3) {
			return
		}
		// Сессия живёт в отдельном сообщении: его можно переслать помощнику, а меню остаётся меню.
		id := b.sendNew(ctx, chat, "⏳ Открываю доступ для отладки…", nil)
		b.markDetached(chat, id)
		if err := h.DebugOpen(chat, id, hours); err != nil {
			b.show(ctx, chat, msg, "❌ "+err.Error(), [][]button{{{"🔑 Ключи для отладки", "w:xk:"}}, menuBack(dbgSec)})
			return
		}
		b.show(ctx, chat, msg, "✅ Доступ для отладки открывается — адреса появятся в сообщении выше через несколько секунд. Перешлите его помощнику.",
			[][]button{{{"🛠 Доступ для отладки", "w:xg:"}}, menuBack(dbgSec)})
	case "xgs":
		if on, _ := h.DebugState(); on {
			id := b.sendNew(ctx, chat, "⏳ …", nil)
			b.markDetached(chat, id)
			h.DebugAct(chat, id, "refresh")
		}
		b.debugStep(ctx, chat, msg, "xg", "")
	case "xgc":
		h.DebugAct(chat, 0, "close")
		b.show(ctx, chat, msg, "⛔ Доступ для отладки закрыт.", [][]button{{{"🛠 Доступ для отладки", "w:xg:"}}, menuBack(dbgSec)})
	case "xk":
		b.debugKeysScreen(ctx, chat, msg, "")
	case "xka":
		st := b.state(chat)
		b.mu.Lock()
		st.await = "dgk:"
		b.mu.Unlock()
		b.show(ctx, chat, msg, "🔑 Пришлите ПУБЛИЧНЫЙ ключ помощника одним сообщением — строку вида\n"+
			"ssh-ed25519 AAAAC3Nza… имя\n(у него это файл ~/.ssh/id_ed25519.pub). Закрытый ключ никогда никому не пересылайте.",
			[][]button{{{"✖️ Отмена", "w:xk:"}}})
	case "xkd":
		i, err := strconv.Atoi(arg)
		keys := h.DebugKeys()
		if err != nil || i < 0 || i >= len(keys) {
			b.debugKeysScreen(ctx, chat, msg, "")
			return
		}
		note := "🗑 Ключ удалён."
		if err := h.DebugKeyDel(keys[i].Fingerprint); err != nil {
			note = "Не удалось удалить: " + err.Error()
		}
		b.debugKeysScreen(ctx, chat, msg, note)
	}
}

func (b *Bot) debugKeysScreen(ctx context.Context, chat, msg int64, note string) {
	keys := b.Hooks.DebugKeys()
	var t strings.Builder
	if note != "" {
		t.WriteString(note + "\n\n")
	}
	t.WriteString("🔑 Ключи для отладки — кому разрешён вход по SSH, пока открыт «🛠 Доступ для отладки».\n")
	var rows [][]button
	if len(keys) == 0 {
		t.WriteString("\nКлючей нет.")
	}
	for i, k := range keys {
		name := k.Comment
		if name == "" {
			name = k.Type
		}
		fmt.Fprintf(&t, "\n%d. %s\n   %s", i+1, name, k.Fingerprint)
		rows = append(rows, []button{{fmt.Sprintf("🗑 Удалить %d. %s", i+1, truncRunes(name, 24)), "w:xkd:" + strconv.Itoa(i)}})
	}
	rows = append(rows, []button{{"➕ Добавить ключ", "w:xka:"}}, []button{{"🛠 Доступ для отладки", "w:xg:"}}, menuBack(dbgSec))
	b.show(ctx, chat, msg, t.String(), rows)
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// debugKeyText — прислан ключ.
func (b *Bot) debugKeyText(ctx context.Context, chat, msg int64, text string) {
	if b.Hooks.DebugKeyAdd == nil || b.debugDenied(ctx, chat, msg) {
		return
	}
	k, err := b.Hooks.DebugKeyAdd(text)
	if err != nil {
		st := b.state(chat)
		b.mu.Lock()
		st.await = "dgk:"
		b.mu.Unlock()
		b.show(ctx, chat, msg, "❌ "+err.Error()+"\n\nПришлите публичный ключ ещё раз.", [][]button{{{"✖️ Отмена", "w:xk:"}}})
		return
	}
	b.debugKeysScreen(ctx, chat, msg, "✅ Ключ добавлен: "+k.Fingerprint)
}

// debugButton — кнопки под сообщением сессии: dr (обновить), dx (продлить), dc (закрыть).
func (b *Bot) debugButton(ctx context.Context, chat, msg int64, kind string) {
	if b.Hooks.DebugAct == nil || b.debugDenied(ctx, chat, msg) {
		return
	}
	act := map[string]string{"dr": "refresh", "dx": "extend", "dc": "close"}[kind]
	if act != "" {
		b.markDetached(chat, msg)
		b.Hooks.DebugAct(chat, msg, act)
	}
}
