//go:build !no_remote

package main

import (
	"fmt"
	"html"
	"log"
	"net/url"
	"regexp"
	"sort"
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

// linkLines — живые ссылки прямо в тексте: «✅ <a href>название</a>», по строке на ссылку (кнопки при
// пересылке сообщения теряются, а ссылки в тексте — нет). Сначала прямой доступ, затем 🇷🇺 CloudPub, затем
// остальные; пароль loca.lt — строкой ниже. Адреса не http/https — текстом <code>.
func linkLines(v []linkView, d directView) string {
	var b strings.Builder
	line := func(u, label string) {
		if webURL(u) {
			fmt.Fprintf(&b, "✅ <a href=\"%s\">%s</a>\n", esc(u), esc(label))
		} else {
			fmt.Fprintf(&b, "✅ %s: <code>%s</code>\n", esc(label), esc(u))
		}
	}
	if d.URL != "" {
		line(d.URL, "🏠 Прямой доступ (белый IP)")
	}
	up := func(rf bool) {
		for _, l := range v {
			if l.State != linkUp || l.URL == "" || l.RF != rf {
				continue
			}
			label := l.Name
			switch {
			case l.RF:
				label += " — работает из РФ"
			case l.Plain:
				label += " (http)"
			}
			line(l.URL, label)
			if l.Extra != "" {
				val := l.Extra
				if i := strings.LastIndex(val, ": "); i >= 0 {
					val = val[i+2:]
				}
				fmt.Fprintf(&b, "🔐 Пароль %s: <code>%s</code>\n", esc(l.Name), esc(strings.TrimSpace(val)))
			}
		}
	}
	up(true)
	up(false)
	return b.String()
}

// directView — прямой доступ по белому IP для HTML-сообщения.
type directView struct {
	URL  string // ссылка (если её можно открыть: http/https с известным адресом)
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
			b.WriteString("Откройте любую ссылку ниже. Из РФ — 🇷🇺 CloudPub; зарубежные обычно через VPN.\n")
		} else {
			b.WriteString("Откройте любую ссылку ниже — какая откроется у вас.\n")
		}
	}
	if links := linkLines(v, d); links != "" {
		b.WriteString("\n" + links)
	}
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
			q = append(q, "🔑 Во всех ссылках один ключ доступа: без него адрес покажет только заглушку. Откройте ссылку один раз — браузер запомнит ключ. Пересылайте это сообщение только тем, кому доверяете. Веб-интерфейс всё равно спросит логин и пароль.")
		} else {
			q = append(q, "⚠️ Ключ доступа выключен (remote.gate = false): адрес открыт всем, кто его знает. Защищает только пароль приложения.")
		}
		q = append(q, "🐕 Если ссылка перестанет открываться, сторожок перезапустит туннель — ссылки здесь обновятся сами.")
	}
	if d.More != "" {
		q = append(q, "", d.More)
	}
	if final && !rf {
		q = append(q, "", "🇷🇺 Из России зарубежные ссылки обычно не открываются без VPN. Подключите CloudPub: «🔓 Удалённый доступ» → «⚙️ Настройка доступа» → «🇷🇺 CloudPub».")
	}
	for len(q) > 0 && q[0] == "" {
		q = q[1:]
	}
	if len(q) > 0 {
		b.WriteString("\n<blockquote expandable>" + strings.Join(q, "\n") + "</blockquote>")
	}
	return strings.TrimRight(b.String(), "\n")
}

// rotHTML — тихое сообщение о смене адресов: заголовок и актуальные ссылки в тексте (кнопка только «🏠 Меню»).
func rotHTML(title string, v []linkView, d directView) string {
	links := linkLines(v, d)
	if links == "" {
		return ""
	}
	return strings.TrimRight("🔄 <b>Обновились ссылки</b> ("+esc(title)+")\n"+links, "\n")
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

// remoteHeaderHTML — открытые доступы (туннели) для шапки «🔓 Удалённый доступ»: каждый — как сообщение доступа.
func remoteHeaderHTML() string {
	tunMu.Lock()
	var list []*access
	for _, a := range accesses {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].App < list[j].App })
	var parts []string
	for _, a := range list {
		gate := a.Proxy != nil && a.Proxy.Key != ""
		parts = append(parts, renderAccessHTML(a.Title, a.Expiry, gate, viewOf(a), a.settled(), a.directHTML()))
	}
	tunMu.Unlock()
	return strings.Join(parts, "\n\n")
}

// extendAccess продлевает открытый доступ (туннели) на d.
func extendAccess(app string, d time.Duration) bool {
	tunMu.Lock()
	a := accesses[app]
	if a != nil {
		a.Expiry = a.Expiry.Add(d)
		saveAccesses()
		log.Printf("доступ %s: продлён до %s", app, a.Expiry.Format("15:04"))
	}
	tunMu.Unlock()
	if a == nil {
		return false
	}
	go a.publish()
	return true
}
