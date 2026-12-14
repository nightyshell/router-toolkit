package tgbot

// «👥 Списки клиентов» — как в веб-интерфейсе KeeneticOS 5.1: незарегистрированные, зарегистрированные,
// заблокированные; карточка клиента; регистрация, политика доступа, диапазон Wi-Fi и настройки клиента.
// Читать может любой разрешённый пользователь, менять — только владелец (Hooks.DebugAllowed); каждое изменение
// пишется в журнал. Все кнопки несут MAC клиента: cl:<действие>:<mac>[:<аргумент>].

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

const clPer = 6

var clMacRe = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}`)

func (b *Bot) isOwner(chat int64) bool {
	return b.Hooks.DebugAllowed != nil && b.Hooks.DebugAllowed(chat)
}

func ownerOnly() string {
	return "🔒 Менять настройки клиентов может только владелец бота. Просмотр доступен всем."
}

func (b *Bot) devClients(devs []Device) []render.Client {
	out := make([]render.Client, len(devs))
	for i, d := range devs {
		out[i] = d.C
		if out[i].MAC == "" {
			out[i].MAC, out[i].IP, out[i].Name, out[i].Online, out[i].Wifi = d.MAC, d.IP, d.Name, d.Online, d.Wifi
			if d.Denied {
				out[i].Access = "deny"
			}
		}
	}
	return out
}

func polTitles(devs []Device) map[string]string {
	m := map[string]string{}
	for _, d := range devs {
		if d.C.Policy != "" && d.PolTitle != "" {
			m[d.C.Policy] = d.PolTitle
		}
	}
	return m
}

// loadDevices перечитывает список клиентов; false — экран ошибки уже показан.
func (b *Bot) loadDevices(ctx context.Context, chat, msg int64) bool {
	if b.Hooks.Devices == nil {
		b.show(ctx, chat, msg, "Недоступно на этом роутере.", [][]button{{{"⬅️ Меню", "home:"}}})
		return false
	}
	list, err := b.Hooks.Devices(ctx)
	if err != nil {
		b.show(ctx, chat, msg, "Не удалось получить список клиентов: "+err.Error(), [][]button{{{"🔄 Ещё раз", "dv:"}}, menuBack(menu.Home)})
		return false
	}
	b.wiz(chat).devs = list
	return true
}

// clientsHub — три списка со счётчиками.
func (b *Bot) clientsHub(ctx context.Context, chat, msg int64) {
	if !b.loadDevices(ctx, chat, msg) {
		return
	}
	w := b.wiz(chat)
	cl := b.devClients(w.devs)
	var cnt [3][2]int // [секция][всего, в сети]
	idx := map[string]int{render.SecUnreg: 0, render.SecReg: 1, render.SecBlocked: 2}
	for _, c := range cl {
		k := idx[render.SectionOf(c)]
		cnt[k][0]++
		if c.Online {
			cnt[k][1]++
		}
	}
	t := fmt.Sprintf("👥 <b>Списки клиентов</b>\n\n🆕 Незарегистрированные: <b>%d</b> (в сети %d)\n✅ Зарегистрированные · В сети: <b>%d/%d</b>\n⛔️ Заблокированные: <b>%d</b>\n\n<i>Клиенты основного сегмента регистрируются сами при первом подключении — кроме устройств с приватным MAC 🕶.</i>",
		cnt[0][0], cnt[0][1], cnt[1][1], cnt[1][0], cnt[2][0])
	if len(cl) == 0 {
		t = "👥 <b>Списки клиентов</b>\n\nСписок пуст."
	}
	rows := [][]button{
		{{fmt.Sprintf("🆕 Незарегистрированные · %d", cnt[0][0]), "cl:l:u:0"}},
		{{fmt.Sprintf("✅ Зарегистрированные · %d/%d", cnt[1][1], cnt[1][0]), "cl:l:r:0"}},
		{{fmt.Sprintf("⛔️ Заблокированные · %d", cnt[2][0]), "cl:l:b:0"}},
		{{"🔄 Обновить", "dv:"}},
		menuBack(menu.Home),
	}
	b.showMode(ctx, chat, msg, t, rows, true)
}

func (b *Bot) clientList(ctx context.Context, chat, msg int64, sec string, page int, fresh bool) {
	w := b.wiz(chat)
	if fresh || w.devs == nil {
		if !b.loadDevices(ctx, chat, msg) {
			return
		}
	}
	if sec != render.SecUnreg && sec != render.SecBlocked {
		sec = render.SecReg
	}
	w.clSec = sec
	cl := b.devClients(w.devs)
	onlyOnline := sec == render.SecReg && !w.clShowOff
	lp := render.ClientList(cl, sec, onlyOnline, page, clPer, polTitles(w.devs))
	w.clPage = lp.Page
	var rows [][]button
	for k, i := range lp.Idx {
		c := cl[i]
		lbl := fmt.Sprintf("%d. %s %s", lp.Page*clPer+k+1, render.ClientIcon(c), c.Title())
		rows = append(rows, []button{{textx.TruncRunes(lbl, 40), "cl:c:" + c.MAC}})
	}
	if lp.Pages > 1 {
		var nav []button
		if lp.Page > 0 {
			nav = append(nav, button{"◀", fmt.Sprintf("cl:l:%s:%d", sec, lp.Page-1)})
		}
		nav = append(nav, button{fmt.Sprintf("%d/%d", lp.Page+1, lp.Pages), "noop:"})
		if lp.Page < lp.Pages-1 {
			nav = append(nav, button{"▶", fmt.Sprintf("cl:l:%s:%d", sec, lp.Page+1)})
		}
		rows = append(rows, nav)
	}
	if sec == render.SecReg {
		if w.clShowOff {
			rows = append(rows, []button{{"🙈 Скрыть клиентов не в сети", "cl:t:r"}})
		} else {
			rows = append(rows, []button{{"👁 Показать клиентов не в сети", "cl:t:r"}})
		}
	}
	rows = append(rows, []button{{"🔄 Обновить", fmt.Sprintf("cl:l:%s:%d:f", sec, lp.Page)}, {"◀ К спискам", "dv:"}}, menuBack(menu.Home))
	b.showMode(ctx, chat, msg, lp.Text, rows, true)
}

// clientDev находит клиента по MAC (при необходимости перечитывает список).
func (b *Bot) clientDev(ctx context.Context, chat int64, mac string) (Device, bool) {
	find := func() (Device, bool) {
		for _, d := range b.wiz(chat).devs {
			if strings.EqualFold(d.MAC, mac) {
				return d, true
			}
		}
		return Device{}, false
	}
	if d, ok := find(); ok {
		return d, true
	}
	if b.Hooks.Devices != nil {
		if list, err := b.Hooks.Devices(ctx); err == nil {
			b.wiz(chat).devs = list
		}
	}
	return find()
}

func devName(d Device) string { return firstOr(d.C.Title(), d.Name, d.IP, d.MAC) }

func defaultRegName(d Device) string {
	return firstOr(d.C.Hostname, d.Name, d.MAC)
}

func (b *Bot) clientCard(ctx context.Context, chat, msg int64, mac, note string) {
	w := b.wiz(chat)
	w.clInSet = false
	d, ok := b.clientDev(ctx, chat, mac)
	if !ok {
		b.clientList(ctx, chat, msg, w.clSec, 0, true)
		return
	}
	var rows [][]button
	known := d.C.Known
	blocked := d.Denied || d.C.Access == "deny"
	if b.isOwner(chat) {
		if !known {
			rows = append(rows, []button{{"✅ Зарегистрировать", "cl:rg:" + mac}})
		} else {
			rows = append(rows, []button{{"✏️ Изменить", "cl:st:" + mac}, {"🗑 Удалить регистрацию", "cl:ur:" + mac}})
		}
		pol := []button{{"🛡 Политика доступа", "cl:po:" + mac}}
		if d.Wifi || d.C.Wifi {
			pol = append(pol, button{"📶 Диапазон Wi-Fi", "cl:bd:" + mac})
		}
		rows = append(rows, pol)
		if !known {
			rows = append(rows, []button{{"✏️ Переименовать", "cl:rn:" + mac}})
		}
		if blocked {
			rows = append(rows, []button{{"✅ Разрешить интернет", "cl:ok:" + mac}})
		} else {
			rows = append(rows, []button{{"⛔️ Заблокировать интернет", "cl:bk:" + mac}})
		}
	}
	rows = append(rows, []button{{"◀ К списку", fmt.Sprintf("cl:l:%s:%d", firstOr2(w.clSec, "r"), w.clPage)}, {"⬅️ Меню", "home:"}})
	text := d.Card
	if !b.isOwner(chat) {
		text += "\n\n<i>" + ownerOnly() + "</i>"
	}
	if note != "" {
		text = note + "\n\n" + text
	}
	b.showMode(ctx, chat, msg, text, rows, true)
}

func firstOr2(a, def string) string {
	if a != "" {
		return a
	}
	return def
}

// back — «назад» из подэкрана: в настройки клиента или в карточку.
func (b *Bot) back(chat int64, mac string) string {
	if b.wiz(chat).clInSet {
		return "cl:st:" + mac
	}
	return "cl:c:" + mac
}

func splitMAC(rest string) (mac, arg string, ok bool) {
	if !clMacRe.MatchString(rest) {
		return "", "", false
	}
	mac = rest[:17]
	if len(rest) > 18 && rest[17] == ':' {
		arg = rest[18:]
	}
	return mac, arg, true
}

var clMutating = map[string]bool{"rg": true, "rd": true, "rn": true, "wk": true, "ur": true, "uy": true, "bk": true, "bg": true,
	"ok": true, "po": true, "pa": true, "bd": true, "ba": true, "vh": true, "sc": true, "sa": true, "pr": true, "pi": true,
	"lm": true, "lo": true, "ln": true, "io": true, "ip": true, "ic": true, "in": true, "st": true}

func (b *Bot) clientStep(ctx context.Context, chat, msg int64, rest string) {
	op, r, _ := strings.Cut(rest, ":")
	switch op {
	case "l":
		f := strings.Split(r, ":")
		n := 0
		if len(f) > 1 {
			n, _ = strconv.Atoi(f[1])
		}
		b.clientList(ctx, chat, msg, f[0], n, len(f) > 2 && f[2] == "f")
		return
	case "t":
		w := b.wiz(chat)
		w.clShowOff = !w.clShowOff
		b.clientList(ctx, chat, msg, render.SecReg, 0, false)
		return
	}
	mac, arg, ok := splitMAC(r)
	if !ok {
		b.clientsHub(ctx, chat, msg)
		return
	}
	if clMutating[op] && !b.isOwner(chat) {
		log.Printf("клиент: отказ не владельцу (чат %d): %s %s", chat, op, mac)
		b.show(ctx, chat, msg, ownerOnly(), [][]button{{{"◀ К клиенту", "cl:c:" + mac}}})
		return
	}
	d, ok := b.clientDev(ctx, chat, mac)
	if !ok && op != "c" {
		b.clientsHub(ctx, chat, msg)
		return
	}
	name := htmlEsc(devName(d))
	w := b.wiz(chat)
	switch op {
	case "c":
		b.clientCard(ctx, chat, msg, mac, "")
	case "rg": // регистрация: спросить имя
		b.askText(ctx, chat, msg, "clreg:"+mac, fmt.Sprintf("✅ <b>Регистрация клиента</b>\n%s\n\nПришлите имя клиента сообщением (до 40 символов) — или нажмите кнопку, чтобы взять имя по умолчанию.", name),
			[][]button{{{"Имя по умолчанию: " + textx.TruncRunes(defaultRegName(d), 24), "cl:rd:" + mac}}, {{"✖️ Отмена", "cl:c:" + mac}}})
	case "rd":
		b.clientDo(ctx, chat, msg, mac, "register", defaultRegName(d), "✅ Клиент зарегистрирован: «"+htmlEsc(defaultRegName(d))+"»")
	case "rn": // имя (регистрация без нового имени = переименование); «Разбудить по сети» здесь же
		rows := [][]button{}
		if known := d.C.Known; known {
			rows = append(rows, []button{{"⏻ Разбудить по сети", "cl:wk:" + mac}})
		}
		rows = append(rows, []button{{"✖️ Отмена", b.back(chat, mac)}})
		kind := "clname:"
		if !d.C.Known {
			kind = "clreg:"
		}
		b.askText(ctx, chat, msg, kind+mac, fmt.Sprintf("✏️ <b>Имя клиента</b>\nСейчас: %s\n\nПришлите новое имя сообщением (до 40 символов).", name), rows)
	case "wk":
		b.clientDo(ctx, chat, msg, mac, "wake", "", "⏻ Пакет «Разбудить по сети» отправлен.")
	case "ur":
		b.showMode(ctx, chat, msg, fmt.Sprintf("🗑 Удалить регистрацию клиента «%s»?\n\nУстройство останется в сети как незарегистрированное: его имя и настройки политики сбросятся. Подключиться оно сможет по-прежнему.", name),
			[][]button{{{"🗑 Да, удалить регистрацию", "cl:uy:" + mac}}, {{"✖️ Отмена", b.back(chat, mac)}}}, true)
	case "uy":
		w.clInSet = false
		b.clientDo(ctx, chat, msg, mac, "unregister", "", "🗑 Регистрация удалена.")
	case "bk":
		b.showMode(ctx, chat, msg, fmt.Sprintf("Заблокировать интернет для «%s»?\n\nУстройство останется в сети, но выйти в интернет не сможет. Блокировку можно снять в любой момент.", name),
			[][]button{{{"⛔️ Да, заблокировать", "cl:bg:" + mac}}, {{"✖️ Отмена", b.back(chat, mac)}}}, true)
	case "bg":
		b.clientDo(ctx, chat, msg, mac, "deny", "", "⛔️ Интернет заблокирован.")
	case "ok":
		b.clientDo(ctx, chat, msg, mac, "permit", "", "✅ Интернет разрешён.")
	case "po":
		b.policyScreen(ctx, chat, msg, d)
	case "pa":
		i, _ := strconv.Atoi(arg)
		if i < 0 || i >= len(w.pick) || w.coptsMAC != mac || w.pickKind != "pol" {
			b.policyScreen(ctx, chat, msg, d)
			return
		}
		p := w.pick[i]
		b.clientDo(ctx, chat, msg, mac, "policy", p.ID, "🛡 Политика доступа: «"+htmlEsc(p.Title)+"»")
	case "bd":
		b.bandScreen(ctx, chat, msg, d)
	case "ba":
		titles := map[string]string{"both": "Оба диапазона", "2.4": "Только 2,4 ГГц", "5": "Только 5 ГГц"}
		if titles[arg] == "" {
			return
		}
		b.clientDo(ctx, chat, msg, mac, "band", arg, "📶 Разрешённые диапазоны: "+titles[arg]+"\n<i>Применится при следующем подключении клиента.</i>")
	case "vh":
		if arg != "on" && arg != "off" {
			return
		}
		note := "📶 Режим VHT-совместимости выключен."
		if arg == "on" {
			note = "📶 Режим VHT-совместимости включён."
		}
		b.clientDo(ctx, chat, msg, mac, "vht", arg, note)
	case "st":
		b.settingsScreen(ctx, chat, msg, d, "")
	case "sc":
		b.scheduleScreen(ctx, chat, msg, d)
	case "sa":
		i, _ := strconv.Atoi(arg)
		if i < 0 || i >= len(w.pick) || w.coptsMAC != mac || w.pickKind != "sch" {
			b.scheduleScreen(ctx, chat, msg, d)
			return
		}
		p := w.pick[i]
		b.clientDo(ctx, chat, msg, mac, "schedule", p.ID, "🗓 Расписание: «"+htmlEsc(p.Title)+"»")
	case "pr":
		cur := d.C.Priority
		if cur == 0 {
			cur = 6
		}
		var rows [][]button
		for p := 1; p <= 7; p++ {
			l := render.PriorityName(p)
			if p == cur {
				l = "✔ " + l
			}
			rows = append(rows, []button{{l, fmt.Sprintf("cl:pi:%s:%d", mac, p)}})
		}
		rows = append(rows, []button{{"◀ Назад", b.back(chat, mac)}})
		b.showMode(ctx, chat, msg, fmt.Sprintf("🚦 <b>Приоритет трафика</b>\n%s\n\nПри нехватке скорости трафик с более высоким приоритетом проходит первым.", name), rows, true)
	case "pi":
		p, _ := strconv.Atoi(arg)
		if p < 1 || p > 7 {
			return
		}
		b.clientDo(ctx, chat, msg, mac, "priority", strconv.Itoa(p), "🚦 Приоритет трафика: "+render.PriorityName(p))
	case "lm":
		cur := render.LimitText(d.C.LimitRx, d.C.LimitTx)
		var rows [][]button
		if d.C.LimitRx > 0 || d.C.LimitTx > 0 {
			rows = append(rows, []button{{"✏️ Изменить значение", "cl:ln:" + mac}}, []button{{"☑️ Выключить ограничение", "cl:lo:" + mac}})
		} else {
			rows = append(rows, []button{{"⬜️ Включить ограничение", "cl:ln:" + mac}})
		}
		rows = append(rows, []button{{"◀ Назад", b.back(chat, mac)}})
		b.showMode(ctx, chat, msg, fmt.Sprintf("🚀 <b>Ограничение скорости</b>\n%s\nСейчас: <b>%s</b>", name, htmlEsc(cur)), rows, true)
	case "ln":
		b.askText(ctx, chat, msg, "clrate:"+mac, fmt.Sprintf("🚀 <b>Ограничение скорости</b>\n%s\n\nПришлите предел сообщением: <code>5</code> или <code>5 Мбит/с</code> — мегабиты, <code>512 Кбит/с</code> — килобиты. Через косую черту можно задать отдельно отдачу: <code>10/2</code>.\nДопустимо от 64 Кбит/с до 1 Гбит/с.", name),
			[][]button{{{"✖️ Отмена", "cl:lm:" + mac}}})
	case "lo":
		b.clientDo(ctx, chat, msg, mac, "limit", "off", "🚀 Ограничение скорости выключено.")
	case "ip":
		b.staticIPScreen(ctx, chat, msg, d)
	case "io":
		b.clientDo(ctx, chat, msg, mac, "ip", "off", "📌 Постоянный IP-адрес отключён.")
	case "ic":
		ip := w.copts.CurrentIP
		if w.coptsMAC != mac || ip == "" {
			ip = d.IP
		}
		b.clientDo(ctx, chat, msg, mac, "ip", ip, "📌 Постоянный IP-адрес: <code>"+htmlEsc(ip)+"</code>")
	case "in":
		cur := d.IP
		b.askText(ctx, chat, msg, "clip:"+mac, fmt.Sprintf("📌 <b>Постоянный IP-адрес</b>\n%s\n\nПришлите адрес IPv4 сообщением, например <code>%s</code>. Он должен быть из диапазона вашей сети и не занят другим устройством.", name, htmlEsc(firstOr2(cur, "192.168.1.50"))),
			[][]button{{{"✖️ Отмена", "cl:ip:" + mac}}})
	case "up":
		o := b.optsFor(ctx, chat, mac)
		t := "🔌 <b>Открытые порты по UPnP</b>\n" + name + "\n\n"
		switch {
		case !o.UPnPKnown:
			t += "Не удалось прочитать правила."
		case len(o.UPnP) == 0:
			t += "Нет правил"
		default:
			for _, l := range o.UPnP {
				t += "• " + htmlEsc(l) + "\n"
			}
		}
		t += "\n<i>Только просмотр: правила создают сами программы.</i>"
		b.showMode(ctx, chat, msg, t, [][]button{{{"◀ Назад", b.back(chat, mac)}}}, true)
	default:
		b.clientsHub(ctx, chat, msg)
	}
}

// askText переходит в режим ожидания текста.
func (b *Bot) askText(ctx context.Context, chat, msg int64, await, text string, rows [][]button) {
	st := b.state(chat)
	b.mu.Lock()
	st.await = await
	b.mu.Unlock()
	b.showMode(ctx, chat, msg, text, rows, true)
}

func (b *Bot) optsFor(ctx context.Context, chat int64, mac string) ClientOpts {
	w := b.wiz(chat)
	if b.Hooks.ClientOpts == nil {
		return ClientOpts{Notes: []string{"настройки роутера недоступны"}}
	}
	o, err := b.Hooks.ClientOpts(ctx, mac)
	if err != nil {
		o.Notes = append(o.Notes, err.Error())
	}
	w.copts, w.coptsMAC = o, mac
	return o
}

func (b *Bot) policyScreen(ctx context.Context, chat, msg int64, d Device) {
	w := b.wiz(chat)
	o := b.optsFor(ctx, chat, d.MAC)
	w.pickKind = "pol"
	w.pick = []PickOpt{{"", "Политика по умолчанию"}, {"", "Политика по умолчанию сегмента"}, {"deny", "Без доступа в интернет"}}
	for _, p := range o.Policies {
		w.pick = append(w.pick, p)
	}
	cur := d.C.Policy
	denied := d.Denied || d.C.Access == "deny"
	var rows [][]button
	for i, p := range w.pick {
		mark := false
		switch {
		case p.ID == "deny":
			mark = denied
		case p.ID == "" && i == 0:
			mark = !denied && cur == ""
		default:
			mark = !denied && p.ID != "" && p.ID == cur
		}
		l := p.Title
		if mark {
			l = "✔ " + l
		}
		rows = append(rows, []button{{textx.TruncRunes(l, 40), fmt.Sprintf("cl:pa:%s:%d", d.MAC, i)}})
	}
	rows = append(rows, []button{{"◀ Назад", b.back(chat, d.MAC)}})
	t := fmt.Sprintf("🛡 <b>Политика доступа</b>\n%s\n\nВыберите политику — она сразу применится к клиенту.", htmlEsc(devName(d)))
	if o.Policies == nil {
		t += "\n\n<i>Свои политики роутера прочитать не удалось — доступны только стандартные варианты.</i>"
	}
	t += "\n<i>«По умолчанию» и «По умолчанию сегмента» — снятие индивидуальной политики клиента.</i>"
	b.showMode(ctx, chat, msg, t, rows, true)
}

func bandTitle(b string) string {
	switch b {
	case "both":
		return "Оба диапазона"
	case "2.4":
		return "Только 2,4 ГГц"
	case "5":
		return "Только 5 ГГц"
	}
	return "не определено"
}

func (b *Bot) bandScreen(ctx context.Context, chat, msg int64, d Device) {
	o := b.optsFor(ctx, chat, d.MAC)
	var rows [][]button
	for _, k := range []string{"both", "2.4", "5"} {
		l := bandTitle(k)
		if o.Band == k {
			l = "✔ " + l
		}
		rows = append(rows, []button{{l, "cl:ba:" + d.MAC + ":" + k}})
	}
	vht := "не определено"
	toggle := button{"⬜️ Включить VHT-совместимость", "cl:vh:" + d.MAC + ":on"}
	if o.VHTKnown {
		vht = "выключен"
		if o.VHT {
			vht = "включён"
			toggle = button{"☑️ Выключить VHT-совместимость", "cl:vh:" + d.MAC + ":off"}
		}
	}
	rows = append(rows, []button{toggle}, []button{{"◀ Назад", b.back(chat, d.MAC)}})
	t := fmt.Sprintf("📶 <b>Разрешённые для подключения диапазоны Wi-Fi</b>\n%s\n\nСейчас: <b>%s</b>\nРежим VHT-совместимости: <b>%s</b>\n\n<i>Изменение вступит в силу при следующем подключении устройства к Wi-Fi.</i>",
		htmlEsc(devName(d)), bandTitle(o.Band), vht)
	if len(o.Notes) > 0 {
		t += "\n\n<i>Не удалось прочитать: " + htmlEsc(strings.Join(o.Notes, "; ")) + ".</i>"
	}
	b.showMode(ctx, chat, msg, t, rows, true)
}

func (b *Bot) scheduleScreen(ctx context.Context, chat, msg int64, d Device) {
	w := b.wiz(chat)
	o := b.optsFor(ctx, chat, d.MAC)
	w.pickKind = "sch"
	w.pick = []PickOpt{{"", "Работает постоянно"}}
	w.pick = append(w.pick, o.Schedules...)
	var rows [][]button
	for i, p := range w.pick {
		l := p.Title
		if p.ID == d.C.Schedule {
			l = "✔ " + l
		}
		rows = append(rows, []button{{textx.TruncRunes(l, 40), fmt.Sprintf("cl:sa:%s:%d", d.MAC, i)}})
	}
	rows = append(rows, []button{{"◀ Назад", b.back(chat, d.MAC)}})
	t := fmt.Sprintf("🗓 <b>Расписание</b>\n%s\n\nВ выбранные часы клиент работает, в остальное время доступ ограничен. Расписания создаются в веб-интерфейсе роутера.", htmlEsc(devName(d)))
	if o.Schedules == nil {
		t += "\n\n<i>Расписания роутера прочитать не удалось.</i>"
	}
	b.showMode(ctx, chat, msg, t, rows, true)
}

func (b *Bot) staticIPScreen(ctx context.Context, chat, msg int64, d Device) {
	o := b.optsFor(ctx, chat, d.MAC)
	cur := "не задан"
	if !o.StaticKnown {
		cur = "не определено"
	} else if o.StaticIP != "" {
		cur = "<code>" + htmlEsc(o.StaticIP) + "</code>"
	}
	var rows [][]button
	if o.StaticKnown && o.StaticIP != "" {
		rows = append(rows, []button{{"✏️ Изменить адрес", "cl:in:" + d.MAC}}, []button{{"☑️ Отключить постоянный IP", "cl:io:" + d.MAC}})
	} else {
		if d.IP != "" {
			rows = append(rows, []button{{"📌 Закрепить текущий " + d.IP, "cl:ic:" + d.MAC}})
		}
		rows = append(rows, []button{{"✏️ Указать другой адрес", "cl:in:" + d.MAC}})
	}
	rows = append(rows, []button{{"◀ Назад", b.back(chat, d.MAC)}})
	b.showMode(ctx, chat, msg, fmt.Sprintf("📌 <b>Постоянный IP-адрес</b>\n%s\n\nСейчас: %s\nТекущий адрес клиента: <code>%s</code>", htmlEsc(devName(d)), cur, htmlEsc(d.IP)), rows, true)
}

// settingsScreen — «⚙️ Настройки клиента»: одна кнопка на параметр, текущее значение в подписи.
func (b *Bot) settingsScreen(ctx context.Context, chat, msg int64, d Device, note string) {
	w := b.wiz(chat)
	w.clInSet = true
	o := b.optsFor(ctx, chat, d.MAC)
	c := d.C
	pol := "по умолчанию"
	switch {
	case d.Denied || c.Access == "deny":
		pol = "без доступа в интернет"
	case d.PolTitle != "":
		pol = d.PolTitle
	case c.Policy != "":
		pol = c.Policy
	}
	sched := "работает постоянно"
	if c.Schedule != "" {
		sched = c.Schedule
		for _, s := range o.Schedules {
			if s.ID == c.Schedule {
				sched = s.Title
			}
		}
	}
	static := "не определено"
	if o.StaticKnown {
		static = "нет"
		if o.StaticIP != "" {
			static = o.StaticIP
		}
	}
	up := "не определено"
	if o.UPnPKnown {
		up = "нет правил"
		if n := len(o.UPnP); n > 0 {
			up = fmt.Sprintf("правил: %d", n)
		}
	}
	m := d.MAC
	btn := func(l, v, cb string) []button { return []button{{textx.TruncRunes(l+": "+v, 44), cb}} }
	rows := [][]button{
		btn("✏️ Имя", devName(d), "cl:rn:"+m),
		btn("🛡 Политика", pol, "cl:po:"+m),
		btn("🗓 Расписание", sched, "cl:sc:"+m),
		btn("🚦 Приоритет", render.PriorityName(c.Priority), "cl:pr:"+m),
		btn("🚀 Лимит скорости", render.LimitText(c.LimitRx, c.LimitTx), "cl:lm:"+m),
		btn("📌 Постоянный IP", static, "cl:ip:"+m),
	}
	if d.Wifi || c.Wifi {
		v := bandTitle(o.Band)
		if o.VHTKnown {
			if o.VHT {
				v += " · VHT вкл"
			} else {
				v += " · VHT выкл"
			}
		}
		rows = append(rows, btn("📶 Диапазоны Wi-Fi", v, "cl:bd:"+m))
	}
	rows = append(rows, btn("🔌 Порты UPnP", up, "cl:up:"+m), []button{{"◀ К клиенту", "cl:c:" + m}, {"⬅️ Меню", "home:"}})
	t := "⚙️ <b>Настройки клиента</b>\n" + htmlEsc(devName(d)) + "\n\nНажмите на параметр, чтобы изменить."
	if len(o.Notes) > 0 {
		t += "\n\n<i>Не удалось прочитать: " + htmlEsc(strings.Join(o.Notes, "; ")) + ".</i>"
	}
	if note != "" {
		t = note + "\n\n" + t
	}
	b.showMode(ctx, chat, msg, t, rows, true)
}

// clientDo выполняет изменение (только владелец), пишет его в журнал и показывает результат или ошибку роутера.
func (b *Bot) clientDo(ctx context.Context, chat, msg int64, mac, act, arg, note string) {
	back := b.back(chat, mac)
	if !b.isOwner(chat) {
		log.Printf("клиент: отказ не владельцу (чат %d): %s %s", chat, act, mac)
		b.show(ctx, chat, msg, ownerOnly(), [][]button{{{"◀ К клиенту", "cl:c:" + mac}}})
		return
	}
	log.Printf("клиент: чат %d (владелец): %s %s %q", chat, act, mac, arg)
	var extra string
	var err error
	switch act {
	case "rename", "deny", "permit":
		if b.Hooks.DeviceOp == nil {
			err = fmt.Errorf("не поддерживается на этом роутере")
		} else {
			err = b.Hooks.DeviceOp(ctx, mac, act, arg)
		}
	default:
		if b.Hooks.ClientSet == nil {
			err = fmt.Errorf("не поддерживается на этом роутере")
		} else {
			extra, err = b.Hooks.ClientSet(ctx, mac, act, arg)
		}
	}
	if err != nil {
		log.Printf("клиент: чат %d: %s %s — ошибка: %v", chat, act, mac, err)
		b.showMode(ctx, chat, msg, "❌ <b>Роутер не принял изменение</b>\n\n"+htmlEsc(err.Error()), [][]button{{{"◀ Назад", back}}, {{"⬅️ Меню", "home:"}}}, true)
		return
	}
	log.Printf("клиент: чат %d: %s %s — выполнено", chat, act, mac)
	if extra != "" && !strings.Contains(note, extra) {
		note += "\n<i>" + htmlEsc(extra) + "</i>"
	}
	if list, e := b.Hooks.Devices(ctx); e == nil {
		b.wiz(chat).devs = list
	}
	if b.wiz(chat).clInSet && act != "unregister" {
		if d, ok := b.clientDev(ctx, chat, mac); ok {
			b.settingsScreen(ctx, chat, msg, d, note)
			return
		}
	}
	b.clientCard(ctx, chat, msg, mac, note)
}

// clientText — клиент прислал текст (имя, предел скорости, IP).
func (b *Bot) clientText(ctx context.Context, chat, msg int64, kind, mac, text string) {
	if !b.isOwner(chat) || !clMacRe.MatchString(mac) {
		b.show(ctx, chat, msg, ownerOnly(), [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	switch kind {
	case "clreg", "clname":
		name := cleanRouterName(text)
		if name == "" {
			b.show(ctx, chat, msg, "Имя пустое или состоит из недопустимых символов. Попробуйте ещё раз.", [][]button{{{"◀ Назад", b.back(chat, mac)}}})
			return
		}
		act, note := "register", "✅ Клиент зарегистрирован: «"+htmlEsc(name)+"»"
		if kind == "clname" {
			act, note = "rename", "✅ Имя сохранено: «"+htmlEsc(name)+"»"
		}
		b.clientDo(ctx, chat, msg, mac, act, name, note)
	case "clrate":
		b.clientDo(ctx, chat, msg, mac, "limit", strings.TrimSpace(text), "🚀 Ограничение скорости: "+htmlEsc(strings.TrimSpace(text)))
	case "clip":
		b.clientDo(ctx, chat, msg, mac, "ip", strings.TrimSpace(text), "📌 Постоянный IP-адрес: <code>"+htmlEsc(strings.TrimSpace(text))+"</code>")
	}
}
