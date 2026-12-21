package tgbot

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

// Управление DDNS: список профилей (без логинов и паролей), включить/выключить (привязка к WAN),
// обновить сейчас, удалить (с подтверждением), добавить. Пароль/токен приходит отдельным сообщением,
// которое бот сразу удаляет, и нигде не показывается и не пишется в журнал.

// ddnsTypes — типы сервисов (как в KeeneticOS) и подписи кнопок.
var ddnsTypes = [][2]string{
	{"noip", "No-IP"}, {"dyndns", "Dyn"}, {"duckdns", "DuckDNS"}, {"desec", "deSEC"},
	{"dnsomatic", "DNS-O-Matic"}, {"opendns", "OpenDNS"}, {"anydns", "AnyDNS"}, {"dnshome", "dnsHome"},
	{"dyndnsfree", "DynDNSfree"}, {"custom", "Свой URL"},
}

const ddnsBack = "dd:"

func ddnsTypeLabel(t string) string {
	for _, x := range ddnsTypes {
		if x[0] == t {
			return x[1]
		}
	}
	return t
}

// ddnsSummary — сводка для заголовка «🌍 Доменное имя и доступ».
func ddnsSummary(list []DDNSProfile) string {
	if len(list) == 0 {
		return "DDNS: не настроены"
	}
	var parts []string
	for i, d := range list {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("ещё %d", len(list)-3))
			break
		}
		mark := "⏸"
		if d.Enabled {
			mark = "✅"
		}
		name := d.Domain
		if name == "" {
			name = d.Name
		}
		p := mark + " " + name
		if d.Status != "" {
			p += " (" + d.Status + ")"
		}
		parts = append(parts, p)
	}
	return "DDNS: " + strings.Join(parts, ", ")
}

// ddnsCB — callback с именем профиля (лимит Telegram — 64 байта).
func ddnsCB(op, name string) (string, bool) {
	d := "dd:" + op + ":" + name
	return d, len(d) <= 64
}

func (b *Bot) ddnsButton(ctx context.Context, chat, msg int64, rest string) {
	if b.Hooks.DDNSList == nil {
		b.show(ctx, chat, msg, "Управление DDNS недоступно в этой сборке.", [][]button{menuBack(menu.Domain)})
		return
	}
	op, arg, _ := strings.Cut(rest, ":")
	switch op {
	case "":
		b.ddnsScreen(ctx, chat, msg, "")
	case "on", "off":
		on := op == "on"
		b.async(ctx, chat, msg, "⏳ Применяю…", func(ctx context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
			if b.Hooks.DDNSToggle == nil {
				return "Недоступно.", [][]button{{{"◀️ Назад", ddnsBack}}}, false, nil
			}
			if err := b.Hooks.DDNSToggle(ctx, arg, on); err != nil {
				return "❌ " + arg, [][]button{{{"◀️ К DDNS", ddnsBack}}}, false, err
			}
			t, rows := b.ddnsView(ctx, map[bool]string{true: "✅ Профиль «" + arg + "» включён.", false: "⏸ Профиль «" + arg + "» выключен."}[on])
			return t, rows, false, nil
		})
	case "up":
		b.async(ctx, chat, msg, "⏳ Обновляю адрес…", func(ctx context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
			if b.Hooks.DDNSUpdate == nil {
				return "Недоступно.", [][]button{{{"◀️ Назад", ddnsBack}}}, false, nil
			}
			if err := b.Hooks.DDNSUpdate(ctx, arg); err != nil {
				return "❌ " + arg, [][]button{{{"◀️ К DDNS", ddnsBack}}}, false, err
			}
			t, rows := b.ddnsView(ctx, "🔄 Обновление «"+arg+"» запрошено — статус обновится через несколько секунд.")
			return t, rows, false, nil
		})
	case "del":
		yes, ok := ddnsCB("dely", arg)
		if !ok {
			return
		}
		b.show(ctx, chat, msg, "🗑 Удалить профиль DDNS «"+arg+"»?\n\nДомен перестанет обновляться. Настройку можно будет создать заново.",
			[][]button{{{"🗑 Да, удалить", yes}}, {{"✖️ Отмена", ddnsBack}}})
	case "dely":
		b.async(ctx, chat, msg, "⏳ Удаляю…", func(ctx context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
			if b.Hooks.DDNSDelete == nil {
				return "Недоступно.", [][]button{{{"◀️ Назад", ddnsBack}}}, false, nil
			}
			if err := b.Hooks.DDNSDelete(ctx, arg); err != nil {
				return "❌ " + arg, [][]button{{{"◀️ К DDNS", ddnsBack}}}, false, err
			}
			t, rows := b.ddnsView(ctx, "🗑 Профиль «"+arg+"» удалён.")
			return t, rows, false, nil
		})
	case "add":
		var rows [][]button
		var row []button
		for _, t := range ddnsTypes {
			row = append(row, button{t[1], "dd:at:" + t[0]})
			if len(row) == 2 {
				rows, row = append(rows, row), nil
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
		rows = append(rows, []button{{"✖️ Отмена", ddnsBack}})
		b.show(ctx, chat, msg, "➕ Новый профиль DDNS\n\nГде зарегистрирован домен?", rows)
	case "at":
		known := false
		for _, t := range ddnsTypes {
			known = known || t[0] == arg
		}
		if !known || b.Hooks.DDNSAdd == nil {
			return
		}
		st := b.state(chat)
		b.mu.Lock()
		st.await = "ddn:" + arg
		b.mu.Unlock()
		b.show(ctx, chat, msg, ddnsAskText(arg), [][]button{{{"✖️ Отмена", ddnsBack}}})
	}
}

// ddnsAskText — что прислать одним сообщением (каждое значение с новой строки).
func ddnsAskText(t string) string {
	lines := "домен\nлогин\nпароль"
	ex := "myhost.example.com\nuser@example.com\nпароль"
	switch t {
	case "duckdns", "desec":
		lines, ex = "домен\nтокен", "myhost.example.com\nтокен"
	case "custom":
		lines, ex = "домен\nлогин (или «-»)\nпароль\nURL обновления", "myhost.example.com\nuser\nпароль\nhttps://ddns.example.com/update"
	}
	return "➕ " + ddnsTypeLabel(t) + "\n\nПришлите одним сообщением, каждое значение с новой строки:\n" + lines +
		"\n\nНапример:\n" + ex + "\n\n🔒 Сообщение с паролем я сразу удалю; пароль уходит только в настройки роутера и нигде не показывается."
}

// parseDDNSInput — разбор сообщения мастера.
func parseDDNSInput(t, text string) (DDNSNew, error) {
	var f []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			f = append(f, l)
		}
	}
	n := DDNSNew{Type: t}
	switch t {
	case "duckdns", "desec":
		if len(f) != 2 {
			return n, fmt.Errorf("нужно 2 строки: домен и токен")
		}
		n.Domain, n.Password = f[0], f[1]
	case "custom":
		if len(f) != 4 {
			return n, fmt.Errorf("нужно 4 строки: домен, логин, пароль, URL")
		}
		n.Domain, n.Username, n.Password, n.URL = f[0], f[1], f[2], f[3]
		if n.Username == "-" {
			n.Username = ""
		}
	default:
		if len(f) != 3 {
			return n, fmt.Errorf("нужно 3 строки: домен, логин, пароль")
		}
		n.Domain, n.Username, n.Password = f[0], f[1], f[2]
	}
	return n, nil
}

// ddnsSecret — пришли данные нового профиля (сообщение уже удалено).
func (b *Bot) ddnsSecret(ctx context.Context, chat, msg int64, t, text string) {
	n, err := parseDDNSInput(t, text)
	if err != nil {
		st := b.state(chat)
		b.mu.Lock()
		st.await = "ddn:" + t
		b.mu.Unlock()
		b.show(ctx, chat, msg, "❌ "+err.Error()+"\n\n"+ddnsAskText(t), [][]button{{{"✖️ Отмена", ddnsBack}}})
		return
	}
	b.async(ctx, chat, msg, "⏳ Создаю профиль DDNS…", func(ctx context.Context, _ *bytes.Buffer) (string, [][]button, bool, error) {
		name, err := b.Hooks.DDNSAdd(ctx, n)
		n.Password = ""
		if err != nil {
			return "❌ Профиль не создан.", [][]button{{{"➕ Попробовать снова", "dd:at:" + t}}, {{"◀️ К DDNS", ddnsBack}}}, false, err
		}
		tx, rows := b.ddnsView(ctx, "✅ Профиль «"+name+"» создан ("+ddnsTypeLabel(t)+", "+n.Domain+").")
		return tx, rows, false, nil
	})
}

func (b *Bot) ddnsScreen(ctx context.Context, chat, msg int64, note string) {
	t, rows := b.ddnsView(ctx, note)
	b.show(ctx, chat, msg, t, rows)
}

// ddnsView — экран управления: профили и кнопки.
func (b *Bot) ddnsView(ctx context.Context, note string) (string, [][]button) {
	var sb strings.Builder
	sb.WriteString(menu.Breadcrumb(menu.Domain) + " › 🌐 DDNS-сервисы\n")
	if note != "" {
		sb.WriteString("\n" + note + "\n")
	}
	list, err := b.Hooks.DDNSList(ctx)
	var rows [][]button
	switch {
	case err != nil:
		sb.WriteString("\n❌ Не удалось прочитать настройки DDNS: " + err.Error() + "\n")
	case len(list) == 0:
		sb.WriteString("\nПрофилей DDNS нет. Добавьте — и у роутера будет постоянное имя вместо меняющегося IP.\n")
	default:
		for _, d := range list {
			st := "⏸ выключен"
			if d.Enabled {
				st = "✅ включён"
			}
			fmt.Fprintf(&sb, "\n• %s — %s\n  %s", d.Name, st, ddnsTypeLabel(d.Provider))
			if d.Domain != "" {
				sb.WriteString(" · " + d.Domain)
			}
			if d.Status != "" {
				sb.WriteString(" · статус: " + d.Status)
			}
			if len(d.Ifaces) > 0 {
				sb.WriteString(" · через " + strings.Join(d.Ifaces, ", "))
			}
			sb.WriteString("\n")
			tog, lbl := "off", "⏸ Выключить"
			if !d.Enabled {
				tog, lbl = "on", "▶️ Включить"
			}
			c1, ok1 := ddnsCB(tog, d.Name)
			c2, ok2 := ddnsCB("up", d.Name)
			c3, ok3 := ddnsCB("del", d.Name)
			if !(ok1 && ok2 && ok3) {
				sb.WriteString("  (имя слишком длинное для кнопок — управляйте в веб-интерфейсе)\n")
				continue
			}
			row := []button{{lbl + " " + truncRunes(d.Name, 16), c1}}
			if d.Enabled {
				row = append(row, button{"🔄 Обновить", c2})
			}
			row = append(row, button{"🗑", c3})
			rows = append(rows, row)
		}
	}
	if b.Hooks.DDNSAdd != nil {
		rows = append(rows, []button{{"➕ Добавить профиль", "dd:add:"}})
	}
	rows = append(rows, menuBack(menu.Domain))
	return strings.TrimRight(sb.String(), "\n"), rows
}
