//go:build !no_remote

package main

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/tz"
)

// Компактное сообщение «Открыть доступ» для Telegram: ссылки — кнопками-ссылками (не длинным текстом),
// сверху — статус, срок и одна подсказка, подробности (ожидающие и упавшие туннели, особенности, ключ) —
// в свёрнутой цитате <blockquote expandable>. Все подставляемые значения экранируются.
// Для CLI остаётся текстовый renderAccess.

// htmlScreen — экран бота, умеющий HTML (tgbot.tgScreen).
type htmlScreen interface {
	UpdateHTML(text string, buttons [][][2]string)
}

var (
	esc       = html.EscapeString
	titleTag  = regexp.MustCompile(`(?is)<title[^>]*>\s*([^<]*?)\s*</title>`)
	statusMsg = map[string]string{"500": "Internal Server Error", "502": "Bad Gateway", "503": "Service Unavailable", "504": "Gateway Timeout", "404": "Not Found", "403": "Forbidden"}
	htmlTag   = regexp.MustCompile(`<[!/a-zA-Z][^<>]*>`)
	httpCode  = regexp.MustCompile(`\bHTTP[ /]*(\d{3})\b`)
)

// shortErr — причина без HTML-страницы ответа: «HTTP 503 <!DOCTYPE html>…» → «HTTP 503 Service Unavailable».
func shortErr(s string) string {
	loc := htmlTag.FindStringIndex(s)
	if loc == nil { // «<» без тега (например «a < b») — не HTML
		return rlog.ShortErr(s)
	}
	head := strings.TrimSpace(s[:loc[0]])
	tail := ""
	if m := titleTag.FindStringSubmatch(s); m != nil && strings.TrimSpace(m[1]) != "" {
		tail = html.UnescapeString(strings.TrimSpace(m[1]))
	} else if m := httpCode.FindStringSubmatch(head); m != nil {
		tail = statusMsg[m[1]]
	}
	if m := httpCode.FindStringSubmatch(head); m != nil && strings.Contains(tail, m[1]) {
		tail = strings.TrimSpace(strings.Replace(tail, m[1], "", 1))
	}
	out := strings.TrimSpace(head + " " + tail)
	if out == "" {
		out = rlog.ShortErr(s)
	}
	return rlog.ShortErr(out)
}

// webURL — годится ли адрес для кнопки-ссылки Telegram (только http/https с хостом).
func webURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && !strings.ContainsAny(p.Host, "<> ")
}

// accessLinkRows — кнопки-ссылки: 🇷🇺 CloudPub во всю ширину сверху, остальные по две в ряд, затем прямой доступ.
func accessLinkRows(v []linkView, direct string) [][][2]string {
	var rows [][][2]string
	var others [][2]string
	for _, l := range v {
		if l.State != linkUp || !webURL(l.URL) {
			continue
		}
		if l.RF {
			rows = append(rows, [][2]string{{"🇷🇺 CloudPub — из РФ", "url:" + l.URL}})
			continue
		}
		label := "🌐 " + l.Name
		if l.Plain {
			label += " (http)"
		}
		others = append(others, [2]string{label, "url:" + l.URL})
	}
	for i := 0; i < len(others); i += 2 {
		rows = append(rows, others[i:min(i+2, len(others))])
	}
	if webURL(direct) {
		rows = append(rows, [][2]string{{"🏠 Прямой доступ (белый IP)", "url:" + direct}})
	}
	return rows
}

// passLines — пароли туннелей (loca.lt) для копирования касанием; ссылки, которые нельзя дать кнопкой, — текстом.
func passLines(v []linkView) string {
	var b strings.Builder
	for _, l := range v {
		if l.State != linkUp {
			continue
		}
		if l.Extra != "" {
			val := l.Extra
			if i := strings.LastIndex(val, ": "); i >= 0 {
				val = val[i+2:]
			}
			fmt.Fprintf(&b, "🔐 Пароль %s: <code>%s</code>\n", esc(l.Name), esc(strings.TrimSpace(val)))
		}
		if l.URL != "" && !webURL(l.URL) {
			fmt.Fprintf(&b, "✅ %s: <code>%s</code>\n", esc(l.Name), esc(l.URL))
		}
	}
	return b.String()
}

// directView — прямой доступ по белому IP для HTML-сообщения.
type directView struct {
	URL  string // ссылка для кнопки (если её можно открыть кнопкой)
	Text string // строки для сообщения (уже HTML)
	More string // подробности для свёрнутой цитаты (уже HTML)
}

// renderAccessHTML — компактное HTML-сообщение доступа. final=false — запуск ещё идёт.
func renderAccessHTML(title string, exp time.Time, gate bool, v []linkView, final bool, d directView) string {
	var b strings.Builder
	up, total, rf := 0, len(v), false
	for _, l := range v {
		if l.State == linkUp {
			up++
		}
		rf = rf || l.RF
	}
	if up == 0 && !final {
		fmt.Fprintf(&b, "⏳ <b>Открываю доступ: %s…</b>\n", esc(title))
	} else {
		fmt.Fprintf(&b, "✅ <b>Доступ открыт: %s</b>\nДействует до %s\n", esc(title), esc(tz.Label(exp)))
	}
	if up > 0 {
		if rf {
			b.WriteString("Нажмите кнопку ниже. Из РФ используйте 🇷🇺 CloudPub; зарубежные — обычно через VPN.\n")
		} else {
			b.WriteString("Нажмите кнопку ниже — откройте любую ссылку, какая откроется у вас.\n")
		}
	}
	b.WriteString(passLines(v))
	b.WriteString(d.Text)
	if !final && up < total {
		fmt.Fprintf(&b, "⏳ Готово ссылок: %d из %d, остальные поднимаются…\n", up, total)
	}

	var q []string
	for _, l := range v {
		name := esc(l.Name)
		switch l.State {
		case linkQueued:
			if final {
				q = append(q, "💤 "+name+" — в запасе: включится, если один из работающих откажет (лимит tunnel.max)")
			} else {
				q = append(q, "⏳ "+name+" — ждёт очереди")
			}
		case linkStarting:
			if l.Died {
				q = append(q, "❌ "+name+" — "+esc(shortErr(l.Why))+", перезапускаю…")
			} else {
				q = append(q, "⏳ "+name+" — запускается…")
			}
		case linkFailed:
			line := "❌ " + name + " — не поднялся: " + esc(shortErr(l.Why))
			if l.Retry != "" {
				line += " (" + esc(l.Retry) + ")"
			}
			q = append(q, line)
		}
	}
	if final && up > 0 {
		var notes []string
		for _, l := range v {
			if l.State != linkUp {
				continue
			}
			if l.Limits != "" {
				notes = append(notes, "• "+esc(l.Name)+": "+esc(l.Limits))
			}
			if l.Note != "" {
				notes = append(notes, "• "+esc(l.Name)+": "+esc(l.Note))
			}
			if l.Plain {
				notes = append(notes, "• "+esc(l.Name)+": без шифрования (http) — ключ и страница идут открытым текстом, только для проверки")
			}
		}
		if len(notes) > 0 {
			q = append(q, "", "Особенности:")
			q = append(q, notes...)
		}
		q = append(q, "")
		if gate {
			q = append(q, "🔑 Во всех ссылках один ключ доступа: без него адрес покажет только заглушку. Откройте ссылку один раз — браузер запомнит ключ. Не пересылайте её. Веб-интерфейс всё равно спросит логин и пароль.")
		} else {
			q = append(q, "⚠️ Ключ доступа выключен (remote.gate = false): адрес открыт всем, кто его знает. Защищает только пароль приложения.")
		}
		q = append(q, "🐕 Если ссылка перестанет открываться, сторожок перезапустит туннель — кнопки здесь обновятся сами.")
	}
	if d.More != "" {
		q = append(q, "", d.More)
	}
	if final && !rf {
		q = append(q, "", "🇷🇺 Из России зарубежные ссылки обычно не открываются без VPN. Подключите CloudPub: «🔓 Удалённый доступ» → «🇷🇺 Подключить CloudPub».")
	}
	for len(q) > 0 && q[0] == "" {
		q = q[1:]
	}
	if len(q) > 0 {
		b.WriteString("\n<blockquote expandable>" + strings.Join(q, "\n") + "</blockquote>")
	}
	return strings.TrimRight(b.String(), "\n")
}

// rotHTML — тихое сообщение о смене адресов: заголовок, пароли; ссылки — кнопками (rotRows).
func rotHTML(title string, v []linkView, d directView) string {
	if len(accessLinkRows(v, "")) == 0 && passLines(v) == "" {
		return ""
	}
	return strings.TrimRight("🔄 <b>Адреса туннелей обновились</b> ("+esc(title)+")\nАктуальные ссылки — кнопками ниже; сообщение доступа выше тоже обновлено.\n"+passLines(v), "\n")
}

// directHTML — прямой доступ по белому IP для HTML-сообщения (вызывать под tunMu).
func (a *access) directHTML() directView {
	d := a.direct
	if d == nil {
		return directView{}
	}
	if d.stop == nil {
		return directView{Text: "❌ Прямой доступ по белому IP не открыт: " + esc(shortErr(d.Err)) + "\n"}
	}
	var dv directView
	if d.External != "" {
		dv.URL = a.Proxy.AccessURL(fmt.Sprintf("http://%s:%d", d.External, d.Port))
	}
	if !webURL(dv.URL) {
		dv.URL = ""
		dv.Text = fmt.Sprintf("🏠 Прямой доступ по белому IP: <code>%s</code>\n", esc(a.Proxy.AccessURL(fmt.Sprintf("http://<внешний IP>:%d", d.Port))))
	}
	more := "🏠 Прямой доступ по белому IP идёт без TLS (http) — не пользуйтесь им в чужих сетях."
	if d.Behind {
		more += fmt.Sprintf(" Роутер за вышестоящим роутером (его WAN %s): там нужен проброс порта TCP %d → %s:%d и разрешение этого порта в его межсетевом экране.",
			esc(d.WAN), d.Port, esc(d.WAN), d.Port)
	}
	dv.More = more
	return dv
}
