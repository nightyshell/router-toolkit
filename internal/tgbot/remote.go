package tgbot

import (
	"context"
	"fmt"
	"html"
	"sort"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/menu"
)

// «🔓 Удалённый доступ» — один экран-статус: в шапке всё, что сейчас открыто из интернета (ссылки, сроки,
// подробности в свёрнутой цитате), или «всё закрыто» и какие локальные сервисы можно открыть. Кнопки — только
// по делу: «Открыть доступ», когда закрыто; «Закрыть доступ», когда открыто; «⚙️ Настройка доступа» — продление,
// обновление ссылок, ещё один сервис и CloudPub.

const remoteRoute = "remote"

func remoteBackRow() []button {
	return []button{{"◀️ Назад", "m:" + menu.Domain}, {"🏠 Меню", "nm:"}}
}

func toRemoteRow() []button {
	return []button{{"◀️ Назад", "m:" + menu.Remote}, {"🏠 Меню", "nm:"}}
}

func (b *Bot) opens() []OpenAccess {
	if b.Hooks.Opens == nil {
		return nil
	}
	o := b.Hooks.Opens()
	sort.SliceStable(o, func(i, j int) bool { return o[i].App < o[j].App })
	return o
}

func isTunnel(o OpenAccess) bool { return strings.HasPrefix(o.Kind, "туннел") }

// remoteCrumb — путь к разделу (как в обычных разделах), HTML.
func (b *Bot) remoteCrumb() string {
	return html.EscapeString(menu.Breadcrumb(menu.Remote)) // ссылки на разделы ставит renderView (crumbify)
}

// localServices — «Веб-интерфейс роутера (:80), SSH (:222)»; open — уже открытые (не показываем).
func (b *Bot) localServices(open map[string]bool) []AppInfo {
	if b.Hooks.Apps == nil {
		return nil
	}
	var out []AppInfo
	for _, a := range b.Hooks.Apps() {
		if a.Running && !open[a.ID] {
			out = append(out, a)
		}
	}
	return out
}

// serviceName — короткое понятное имя сервиса: «Web-интерфейс», «SSH», остальные — без пояснений в скобках.
func serviceName(a AppInfo) string {
	switch a.ID {
	case "keenetic":
		return "Web-интерфейс"
	case "ssh":
		return "SSH"
	}
	n, _, _ := strings.Cut(a.Name, " (")
	return strings.TrimSpace(n)
}

// servicesList — «• Web-интерфейс <code>:80</code>» по строке на сервис (HTML).
func servicesList(list []AppInfo) string {
	var p []string
	for _, a := range list {
		p = append(p, fmt.Sprintf("• %s <code>:%d</code>", html.EscapeString(serviceName(a)), a.Port))
	}
	return strings.Join(p, "\n")
}

// remoteView — экран раздела.
func (b *Bot) remoteView(ctx context.Context) view {
	opens := b.opens()
	var sb strings.Builder
	sb.WriteString(b.remoteCrumb() + "\n\n")
	if len(opens) == 0 {
		sb.WriteString("🔒 <b>Из интернета сейчас всё закрыто</b>")
		if l := servicesList(b.localServices(nil)); l != "" {
			sb.WriteString("\n\nЛокальные сервисы:\n" + l)
		}
		return view{sb.String(), true, [][]button{{{"🔓 Открыть доступ", "c:remote_open"}},
			{{"⚙️ Настройка доступа", "rs:"}}, remoteBackRow()}}
	}
	if b.Hooks.RemoteHeader != nil {
		if h := b.Hooks.RemoteHeader(); h != "" {
			sb.WriteString(h + "\n")
		}
	}
	for _, o := range opens {
		if !isTunnel(o) {
			fmt.Fprintf(&sb, "\n🔌 <b>%s</b> — %s %s, до %s", html.EscapeString(o.Title), html.EscapeString(o.Kind),
				html.EscapeString(o.Detail), o.Expires.In(time.Local).Format("15:04"))
		}
	}
	return view{strings.TrimRight(sb.String(), "\n"), true, [][]button{{{"⛔ Закрыть доступ", "rk:"}},
		{{"⚙️ Настройка доступа", "rs:"}}, remoteBackRow()}}
}

func (b *Bot) remoteScreen(ctx context.Context, chat, msg int64) {
	b.renderView(ctx, chat, msg, remoteRoute, b.remoteView(ctx))
}

// remoteSettings — «⚙️ Настройка доступа».
func (b *Bot) remoteSettings(ctx context.Context, chat, msg int64) {
	opens := b.opens()
	var rows [][]button
	text := b.remoteCrumb() + " › ⚙️ Настройка доступа"
	open := map[string]bool{}
	tunnels := 0
	for _, o := range opens {
		open[o.App] = true
		if isTunnel(o) {
			tunnels++
		}
	}
	if tunnels > 0 && b.Hooks.AccessExtend != nil {
		rows = append(rows, []button{{"⏳ Продлить доступ на 1 час", "rx:"}})
	}
	if len(opens) > 0 && b.Hooks.AccessRefresh != nil {
		rows = append(rows, []button{{"🔄 Обновить ссылки", "rr:"}})
	}
	if len(opens) > 0 && len(b.localServices(open)) > 0 {
		rows = append(rows, []button{{"➕ Открыть ещё сервис", "c:remote_open"}})
	}
	if b.Hooks.CloudPub != nil {
		if on, _ := b.Hooks.CloudPub(); on {
			rows = append(rows, []button{{"🇷🇺 CloudPub: подключён", "w:cp:"}})
		} else {
			rows = append(rows, []button{{"🇷🇺 CloudPub: не подключён", "w:cp:"}})
			text += "\n\n🇷🇺 CloudPub — туннель с серверами в России: ссылки открываются из РФ без VPN."
		}
	}
	rows = append(rows, toRemoteRow())
	b.renderView(ctx, chat, msg, remoteRoute+":set", view{text, true, rows})
}

// remoteAct — кнопки раздела: rk (закрыть), rx (продлить), rr (обновить ссылки). arg — приложение или "*".
func (b *Bot) remoteAct(ctx context.Context, chat, msg int64, kind, arg string) {
	h := b.Hooks
	opens := b.opens()
	var pick []OpenAccess
	for _, o := range opens {
		if kind != "rx" || isTunnel(o) {
			pick = append(pick, o)
		}
	}
	if arg == "" && len(pick) > 1 && kind != "rr" { // несколько — выбрать
		title := map[string]string{"rk": "Какой доступ закрыть?", "rx": "Какой доступ продлить на 1 час?"}[kind]
		var rows [][]button
		for _, o := range pick {
			rows = append(rows, []button{{o.Title, kind + ":" + o.App}})
		}
		rows = append(rows, []button{{map[string]string{"rk": "⛔ Закрыть все", "rx": "⏳ Продлить все"}[kind], kind + ":*"}}, toRemoteRow())
		b.renderView(ctx, chat, msg, remoteRoute+":pick", view{b.remoteCrumb() + "\n\n" + title, true, rows})
		return
	}
	for _, o := range pick {
		if arg != "" && arg != "*" && o.App != arg {
			continue
		}
		switch kind {
		case "rk":
			if h.AccessClose != nil {
				h.AccessClose(o.App)
			}
		case "rx":
			if h.AccessExtend != nil {
				h.AccessExtend(o.App, time.Hour)
			}
		case "rr":
			if h.AccessRefresh != nil {
				h.AccessRefresh(o.App)
			}
		}
	}
	b.remoteScreen(ctx, chat, msg)
}
