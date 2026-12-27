package tgbot

import (
	"context"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

// Экран «🔄 Обновить rtk»: проверка новейшей релиза, подтверждение, установка с перезапуском. Только владелец.

func (b *Bot) updateDenied(ctx context.Context, chat, msg int64) bool {
	if b.Hooks.DebugAllowed != nil && b.Hooks.DebugAllowed(chat) {
		return false
	}
	b.show(ctx, chat, msg, "🔄 Обновлять rtk может только владелец бота.", [][]button{menuBack(menu.Entware)})
	return true
}

// shortNotes — начало описания релиза без разметки.
func shortNotes(s string, n int) string {
	r := strings.NewReplacer("**", "", "`", "", "__", "", "\r", "")
	var out []string
	for _, l := range strings.Split(r.Replace(s), "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#"))
		if l != "" {
			out = append(out, l)
		}
	}
	t := strings.Join(out, "\n")
	if rs := []rune(t); len(rs) > n {
		t = string(rs[:n]) + "…"
	}
	return t
}

func (b *Bot) updateStep(ctx context.Context, chat, msg int64, step, arg string) {
	h := b.Hooks
	if h.UpdateCheck == nil || h.UpdateRun == nil || b.updateDenied(ctx, chat, msg) {
		return
	}
	ctx = context.WithoutCancel(ctx) // шаги обновления дописывают экран из фоновых горутин после возврата обработчика
	switch step {
	case "suc":
		if h.SetUpdateChannel == nil || h.UpdateChannel == nil {
			return
		}
		if arg != "main" && arg != "dev" {
			return
		}
		if err := h.SetUpdateChannel(arg); err != nil {
			t := "🔄 Обновление rtk\n\n❌ Не удалось сменить канал обновлений: " + err.Error() + updateChannelText(h, UpdateInfo{})
			rows := append(updateChannelRows(h), []button{{"🔄 Проверить снова", "w:su:"}}, menuBack(menu.Entware))
			b.show(ctx, chat, msg, t, rows)
			return
		}
		b.updateStep(ctx, chat, msg, "su", "")
	case "su":
		b.show(ctx, chat, msg, "🔄 Обновление rtk\n\n⏳ Проверяю новую версию на GitHub…"+updateChannelText(h, UpdateInfo{}), updateChannelRows(h))
		bctx := context.WithoutCancel(ctx) // фоновая работа и её итоговые сообщения переживают обработчик
		go func() {
			ctx := bctx
			defer safe.Recover("tgbot/update")
			cctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			info, err := h.UpdateCheck(cctx)
			// Пока шла проверка, канал могли переключить: экран нового канала покажет другая проверка.
			if h.UpdateChannel != nil && info.Channel != "" && info.Channel != h.UpdateChannel() {
				return
			}
			again := button{"🔄 Проверить снова", "w:su:"}
			chText := updateChannelText(h, info)
			rows := func(first ...[]button) [][]button {
				out := append([][]button{}, first...)
				out = append(out, []button{again})
				out = append(out, updateChannelRows(h)...)
				return append(out, menuBack(menu.Entware))
			}
			if err != nil {
				b.show(ctx, chat, msg, "🔄 Обновление rtk\n\n❌ Не удалось проверить: "+err.Error()+"\n\nСейчас: "+info.Current+chText,
					rows())
				return
			}
			if !info.Newer {
				t := "🔄 Обновление rtk\n\n✅ Установлена новейшая версия: " + info.Current
				if h.UpdateChannel != nil && info.Latest != "" && info.Latest != info.Current {
					t = "🔄 Обновление rtk\n\n✅ В этом канале нет версии новее установленной.\nСейчас: " + info.Current + "\nВ канале: " + info.Latest
				}
				b.show(ctx, chat, msg, t+chText, rows())
				return
			}
			t := "🔄 Обновление rtk\n\nСейчас: " + info.Current + "\nДоступна: " + info.Latest
			if n := shortNotes(info.Notes, 700); n != "" {
				t += "\n\nЧто нового:\n" + n
			}
			t += "\n\nСкачаю сборку для этого роутера, сверю контрольную сумму, заменю rtk (прежняя версия сохранится) и перезапущу. " +
				"Бот ненадолго замолчит и напишет, когда вернётся. Если новая версия не запустится, вернётся прежняя."
			data := "w:suy:" + info.Latest
			if info.Channel != "" {
				data += "@" + info.Channel
			}
			b.show(ctx, chat, msg, t+chText, rows([]button{{"⬇️ Обновить до " + info.Latest, data}}))
		}()
	case "suy":
		tag, ch, hasCh := strings.Cut(arg, "@")
		if tag == "" {
			return
		}
		if hasCh && h.UpdateChannel != nil && ch != h.UpdateChannel() {
			// Кнопка осталась от другого канала — показать актуальный экран, ничего не устанавливая.
			b.updateStep(ctx, chat, msg, "su", "")
			return
		}
		if !b.beginUpdate(chat, msg, tag) {
			b.show(ctx, chat, msg, updatingText, nil)
			return
		}
		var mu sync.Mutex
		var lines []string
		cur := msg
		show := func(extra string) {
			mu.Lock()
			defer mu.Unlock()
			t := "🔄 Обновление rtk до " + tag + "\n\n" + strings.Join(lines, "\n")
			if extra != "" {
				t += "\n\n" + extra
			}
			cur = b.show(ctx, chat, cur, t, nil) // без кнопок: во время обновления ничего нажимать не нужно
		}
		show("⏳ Работаю…")
		bctx := context.WithoutCancel(ctx) // фоновая работа и её итоговые сообщения переживают обработчик
		go func() {
			ctx := bctx
			defer safe.Recover("tgbot/update")
			cctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			err := h.UpdateRun(cctx, tag, lineWriter(func(l string) {
				mu.Lock()
				lines = append(lines, "• "+l)
				mu.Unlock()
				show("⏳ Работаю…")
			}))
			if err != nil {
				b.endUpdate()
				mu.Lock()
				defer mu.Unlock()
				b.show(ctx, chat, cur, "⚠️ Обновление не удалось, вернулась "+curVersion(h)+"\n\n"+strings.Join(lines, "\n")+"\n\n❌ "+err.Error(),
					[][]button{{{"🏠 Меню", "nm:"}}})
				return
			}
			mu.Lock()
			defer mu.Unlock()
			// запоминаем итоговое сообщение о ходе обновления: новый демон после перезапуска его отредактирует
			if h.UpdateProgress != nil {
				h.UpdateProgress(chat, cur)
			}
			b.show(ctx, chat, cur, "🔄 Обновление rtk до "+tag+"\n\n"+strings.Join(lines, "\n")+
				"\n\n✅ Скачано и проверено. rtk перезапускается — бот вернётся через полминуты и напишет «rtk обновлён».\n\n"+updatingText, nil)
		}()
	}
}

type lineWriter func(string)

func (f lineWriter) Write(p []byte) (int, error) {
	for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			f(l)
		}
	}
	return len(p), nil
}

func curVersion(h Hooks) string {
	if h.UpdateCurrent != nil {
		return h.UpdateCurrent()
	}
	return "прежняя версия"
}

func updateChannelText(h Hooks, info UpdateInfo) string {
	if h.UpdateChannel == nil {
		return ""
	}
	ch := h.UpdateChannel()
	t := "\n\nКанал обновлений: " + ch + "\nmain — стабильные версии, dev — тестовые сборки."
	if info.Fallback && ch == "main" {
		t += "\nСтабильных версий пока нет, поэтому main получает новейшую тестовую сборку."
	}
	return t
}

func updateChannelRows(h Hooks) [][]button {
	if h.UpdateChannel == nil || h.SetUpdateChannel == nil {
		return nil
	}
	if h.UpdateChannel() == "dev" {
		return [][]button{{{"🔁 Переключить на main (стабильные версии)", "w:suc:main"}}}
	}
	return [][]button{{{"🔁 Переключить на dev (тестовые сборки)", "w:suc:dev"}}}
}
