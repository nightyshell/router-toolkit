//go:build !no_tgbot

package main

import (
	"log"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/debugssh"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

func fillDebugHooks(h *tgbot.Hooks, env *core.Env) {
	// владелец или действующий администратор: администратор может всё то же, кроме управления администраторами
	h.DebugAllowed = func(chat int64) bool { return debugOwner(env, chat) || botAdmins.AdmActive(chat) }
	h.IsBotOwner = func(chat int64) bool { return debugOwner(env, chat) }
	h.OwnerChat = func() int64 { return ownerChatID(env) }
	h.DebugKeys = func() []tgbot.DebugKey {
		var r []tgbot.DebugKey
		for _, k := range debugssh.LoadKeys(debugKeysPath) {
			r = append(r, tgbot.DebugKey{Type: k.Type, Fingerprint: k.Fingerprint, Comment: k.Comment})
		}
		return r
	}
	h.DebugKeyAdd = func(line string) (tgbot.DebugKey, error) {
		k, _, err := debugssh.AddKey(debugKeysPath, line)
		if err != nil {
			return tgbot.DebugKey{}, err
		}
		log.Printf("отладка: ключ %s %s добавлен через бота", k.Fingerprint, k.Comment)
		return tgbot.DebugKey{Type: k.Type, Fingerprint: k.Fingerprint, Comment: k.Comment}, nil
	}
	h.DebugKeyDel = func(fp string) error {
		log.Printf("отладка: ключ %s удалён через бота", fp)
		return debugssh.RemoveKey(debugKeysPath, fp)
	}
	h.IsDetached = func(chat, msg int64) bool { st := loadDebug(); return st.Chat == chat && st.Msg == msg && msg > 0 }
	h.DebugState = func() (bool, string) {
		st := loadDebug()
		return st.Open, debugText(st)
	}
	h.DebugOpen = func(chat, msg int64, hours int) error { return debugOpen(hours, chat, msg) }
	h.DebugAct = func(chat, msg int64, act string) {
		switch act {
		case "close":
			if msg != 0 {
				debugBind(chat, msg)
			}
			if loadDebug().Open {
				debugShutdown("закрыто кнопкой")
				return
			}
			debugPublishState(loadDebug(), "Доступ для отладки уже закрыт.")
		case "extend":
			debugBind(chat, msg)
			debugExtend()
		default:
			debugBind(chat, msg)
			debugPublish()
		}
	}
}
