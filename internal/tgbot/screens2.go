package tgbot

import (
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/safe"

	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/textx"
)

// ---------- Устройства ----------

func firstOr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return "без имени"
}

// ---------- Wi-Fi ----------

func (b *Bot) wifiScreen(ctx context.Context, chat, msg int64) {
	if b.Hooks.Wifi == nil {
		b.show(ctx, chat, msg, "Недоступно на этом роутере.", [][]button{{{"⬅️ Меню", "home:"}}})
		return
	}
	nets, err := b.Hooks.Wifi(ctx)
	if err != nil {
		b.show(ctx, chat, msg, "Не удалось получить список сетей: "+err.Error(), [][]button{{{"🔄 Ещё раз", "wl:"}}, menuBack(menu.Home)})
		return
	}
	w := b.wiz(chat)
	w.wifis = nets
	var rows [][]button
	for i, n := range nets {
		lbl := iconUp(n.Up) + " " + n.Title
		if n.SSID != "" {
			lbl += " · " + n.SSID
		}
		rows = append(rows, []button{{textx.TruncRunes(lbl, 40), "w:wn:" + strconv.Itoa(i)}})
	}
	rows = append(rows, []button{{"🔄 Обновить", "wl:"}, {"⬅️ Меню", "home:"}})
	t := "📶 Wi-Fi сети\n\n🟢 включена, ⚪️ выключена.\nВыберите сеть."
	if len(nets) == 0 {
		t = "📶 Wi-Fi\n\nСети не найдены."
	}
	b.show(ctx, chat, msg, t, rows)
}

func (b *Bot) wifiByArg(chat int64, arg string) (WifiNet, int, bool) {
	w := b.wiz(chat)
	i, err := strconv.Atoi(arg)
	if err != nil || i < 0 || i >= len(w.wifis) {
		return WifiNet{}, 0, false
	}
	return w.wifis[i], i, true
}

func (b *Bot) wifiCard(ctx context.Context, chat, msg int64, i int, note string) {
	n := b.wiz(chat).wifis[i]
	idx := strconv.Itoa(i)
	state := "выключена"
	toggle := button{"🟢 Включить", "w:wo:" + idx + ":on"}
	if n.Up {
		state = "включена"
		toggle = button{"⏻ Выключить", "w:wo:" + idx + ":off"}
	}
	kind := ""
	if n.Guest {
		kind = " (гостевая)"
	}
	t := fmt.Sprintf("📶 <b>%s</b>%s\nИмя сети: <b>%s</b>\nСостояние: <b>%s</b>", htmlEsc(n.Title), kind, htmlEsc(firstOr(n.SSID)), state)
	if note != "" {
		t = note + "\n\n" + t
	}
	rows := [][]button{
		{toggle},
		{{"👁 Показать пароль", "w:ws:" + idx}, {"🔑 Сменить пароль", "w:wp:" + idx}},
		{{"📷 QR-код", "w:wq:" + idx}, {"📱 Профиль для iPhone", "w:wi:" + idx}},
		{{"◀ К сетям", "wl:"}, {"⬅️ Меню", "home:"}},
	}
	b.showMode(ctx, chat, msg, t, rows, true)
}

// ValidWifiPass проверяет пароль Wi-Fi: 8–63 печатных ASCII без пробела и символов, ломающих разбор команды.
func ValidWifiPass(p string) string {
	if n := len(p); n < 8 || n > 63 {
		return "Пароль должен быть от 8 до 63 символов."
	}
	for _, r := range p {
		if r < 0x21 || r > 0x7e {
			return "Допустимы только латинские буквы, цифры и знаки (без пробелов и русских букв)."
		}
		if strings.ContainsRune("\"'\\`", r) {
			return "Нельзя использовать кавычки, обратный слэш и апостроф."
		}
	}
	return ""
}

// WifiQR — строка подключения в формате, который понимают камеры телефонов (WIFI:T:WPA;S:…;P:…;;).
// Спецсимволы \ ; , : " в имени и пароле экранируются.
func WifiQR(ssid, pass string) string {
	return "WIFI:T:WPA;S:" + wifiField(ssid) + ";P:" + wifiField(pass) + ";;"
}

func (b *Bot) wifiStep(ctx context.Context, chat, msg int64, step, arg string) {
	idx, sub, _ := strings.Cut(arg, ":")
	n, i, ok := b.wifiByArg(chat, idx)
	if !ok {
		b.wifiScreen(ctx, chat, msg)
		return
	}
	w := b.wiz(chat)
	back := "w:wn:" + idx
	switch step {
	case "wn":
		w.secretMsg = 0
		b.wifiCard(ctx, chat, msg, i, "")
	case "wo": // on | off | offc
		if b.Hooks.WifiOp == nil {
			return
		}
		switch sub {
		case "off":
			b.show(ctx, chat, msg, fmt.Sprintf("Выключить сеть «%s»?\n\nВсе устройства, подключённые к ней, отключатся. Если вы сейчас в этой сети, связь с роутером пропадёт.", firstOr(n.SSID, n.Title)),
				[][]button{{{"⏻ Да, выключить", "w:wo:" + idx + ":offc"}}, {{"✖️ Отмена", back}}})
		case "on", "offc":
			op := "on"
			if sub == "offc" {
				op = "off"
			}
			if err := b.Hooks.WifiOp(ctx, n.ID, op, ""); err != nil {
				b.show(ctx, chat, msg, "Не получилось: "+err.Error(), [][]button{{{"◀ Назад", back}}})
				return
			}
			b.refreshWifi(ctx, chat, msg, n.ID, map[string]string{"on": "✅ Сеть включена.", "off": "✅ Сеть выключена."}[op])
		}
	case "ws", "wq", "wi":
		what := "пароль сети"
		switch step {
		case "wq":
			what = "QR-код подключения (в нём зашит пароль)"
		case "wi":
			what = "файл-профиль Wi-Fi для iPhone (пароль лежит внутри файла)"
		}
		b.show(ctx, chat, msg, fmt.Sprintf("Показать %s «%s» в чате?\n\nСообщение будет в чате около минуты, потом исчезнет.", what, firstOr(n.SSID, n.Title)),
			[][]button{{{"👁 Да, показать", "w:" + step + "c:" + idx}}, {{"✖️ Отмена", back}}})
	case "wsc", "wqc", "wic":
		if b.Hooks.WifiSecret == nil {
			return
		}
		ssid, pass, err := b.Hooks.WifiSecret(ctx, n.ID)
		if err != nil || pass == "" {
			t := "Пароль прочитать не удалось."
			if err != nil {
				t += "\n" + err.Error()
			} else {
				t += "\nВозможно, эта прошивка не отдаёт пароль в открытом виде."
			}
			b.show(ctx, chat, msg, t, [][]button{{{"◀ Назад", back}}})
			return
		}
		var t string
		switch step {
		case "wsc":
			t = fmt.Sprintf("🔐 Сеть: <b>%s</b>\nПароль: <code>%s</code>", htmlEsc(ssid), htmlEsc(pass))
		case "wqc", "wic":
			var err error
			if step == "wqc" {
				err = b.sendWifiQR(ctx, chat, ssid, pass)
			} else {
				err = b.sendWifiProfile(ctx, chat, ssid, pass)
			}
			if err != nil {
				if step == "wqc" { // запасной путь: строка, которую понимает любой генератор QR
					t = fmt.Sprintf("📷 Картинку отправить не получилось (%s).\nСтрока подключения:\n<code>%s</code>\n\nВставьте её в любой генератор QR-кодов.", htmlEsc(err.Error()), htmlEsc(WifiQR(ssid, pass)))
					break
				}
				b.show(ctx, chat, msg, "Файл отправить не получилось: "+err.Error(), [][]button{{{"◀ Назад", back}}})
				return
			}
			what := "QR-код"
			if step == "wic" {
				what = "Профиль для iPhone"
			}
			b.wifiCard(ctx, chat, msg, i, "✅ "+what+" отправлен ниже. Он исчезнет из чата через минуту (или нажмите «Скрыть сейчас» под ним).")
			return
		}
		b.showMode(ctx, chat, msg, t+"\n\n⏳ Скрою через минуту.", [][]button{{{"🙈 Скрыть сейчас", back}}}, true)
		w.secretMsg = msg
		ttl := b.SecretTTL
		if ttl == 0 {
			ttl = time.Minute
		}
		if ttl > 0 {
			time.AfterFunc(ttl, func() {
				defer safe.Recover("tgbot/secret")
				b.mu.Lock()
				still := w.secretMsg == msg
				if still {
					w.secretMsg = 0
				}
				b.mu.Unlock()
				if still {
					b.wifiCard(context.Background(), chat, msg, i, "")
				}
			})
		}
	case "wp":
		st := b.state(chat)
		b.mu.Lock()
		st.await = "wpw:" + idx
		b.mu.Unlock()
		b.show(ctx, chat, msg, fmt.Sprintf("🔑 Новый пароль для «%s»\n\nПришлите пароль сообщением: 8–63 символа, латиница, цифры и знаки, без пробелов и кавычек.\nЯ удалю ваше сообщение с паролем.", firstOr(n.SSID, n.Title)),
			[][]button{{{"✖️ Отмена", back}}})
	case "wy": // подтверждено: меняем
		if w.pendPW == "" || w.pendNet != i || b.Hooks.WifiOp == nil {
			b.wifiCard(ctx, chat, msg, i, "Пароль не задан, начните заново.")
			return
		}
		pw := w.pendPW
		w.pendPW = ""
		if err := b.Hooks.WifiOp(ctx, n.ID, "password", pw); err != nil {
			b.show(ctx, chat, msg, "Не получилось сменить пароль: "+err.Error(), [][]button{{{"◀ Назад", back}}})
			return
		}
		b.refreshWifi(ctx, chat, msg, n.ID, "✅ Пароль изменён. Подключите устройства заново.")
	}
}

func (b *Bot) refreshWifi(ctx context.Context, chat, msg int64, id, note string) {
	w := b.wiz(chat)
	if nets, err := b.Hooks.Wifi(ctx); err == nil {
		w.wifis = nets
	}
	for i, n := range w.wifis {
		if n.ID == id {
			b.wifiCard(ctx, chat, msg, i, note)
			return
		}
	}
	b.wifiScreen(ctx, chat, msg)
}

// wifiPassword: пришёл новый пароль (сообщение с ним уже удалено). Просим подтверждение, пароль не показываем.
func (b *Bot) wifiPassword(ctx context.Context, chat, msg int64, arg, text string) {
	n, i, ok := b.wifiByArg(chat, arg)
	if !ok {
		b.wifiScreen(ctx, chat, msg)
		return
	}
	pw := strings.TrimSpace(text)
	if why := ValidWifiPass(pw); why != "" {
		st := b.state(chat)
		b.mu.Lock()
		st.await = "wpw:" + arg
		b.mu.Unlock()
		b.show(ctx, chat, msg, "🔑 "+why+"\n\nПришлите пароль ещё раз.", [][]button{{{"✖️ Отмена", "w:wn:" + arg}}})
		return
	}
	w := b.wiz(chat)
	w.pendPW, w.pendNet = pw, i
	b.show(ctx, chat, msg, fmt.Sprintf("Сменить пароль сети «%s»?\n\nВсе устройства в этой сети отключатся, и их нужно будет подключить заново с новым паролем.", firstOr(n.SSID, n.Title)),
		[][]button{{{"🔑 Да, сменить", "w:wy:" + arg}}, {{"✖️ Отмена", "w:wn:" + arg}}})
}

// ---------- Уведомления ----------

var quietPresets = []string{"", "23:00-07:00", "00:00-08:00"}

func (b *Bot) notifyStep(ctx context.Context, chat, msg int64, step, arg string) {
	if b.Hooks.Notify == nil {
		b.show(ctx, chat, msg, "Недоступно.", [][]button{menuBack(menu.Entware)})
		return
	}
	switch step {
	case "nt":
		for _, k := range b.Hooks.Notify() {
			if k.ID == arg && b.Hooks.NotifySet != nil {
				_ = b.Hooks.NotifySet(k.ID, !k.On)
			}
		}
	case "nq":
		if b.Hooks.NotifyQuiet != nil && b.Hooks.SetQuiet != nil {
			cur := b.Hooks.NotifyQuiet()
			next := quietPresets[0]
			for i, p := range quietPresets {
				if p == cur {
					next = quietPresets[(i+1)%len(quietPresets)]
					break
				}
			}
			_ = b.Hooks.SetQuiet(next)
		}
	}
	var rows [][]button
	for _, k := range b.Hooks.Notify() {
		mark := "⬜"
		if k.On {
			mark = "✅"
		}
		rows = append(rows, []button{{mark + " " + k.Title, "w:nt:" + k.ID}})
	}
	quiet := ""
	if b.Hooks.NotifyQuiet != nil {
		q := b.Hooks.NotifyQuiet()
		lbl := "выкл"
		if q != "" {
			lbl = q
		}
		rows = append(rows, []button{{"🌙 Тихие часы: " + lbl, "w:nq:"}})
		quiet = "\n\nВ тихие часы уведомления не отправляются (события за это время не пересылаются позже)."
	}
	rows = append(rows, []button{{"◀️ Назад", "nc:"}, {"🏠 Меню", "nm:"}})
	b.show(ctx, chat, msg, "🔔 Уведомления › ⚙️ Настройки алертов\n\nБот пришлёт сообщение, когда это произойдёт. Нажмите, чтобы включить или выключить.\nПроверка — примерно раз в минуту."+quiet, rows)
}
