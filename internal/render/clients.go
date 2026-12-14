package render

// «Списки клиентов» как в веб-интерфейсе KeeneticOS 5.1: незарегистрированные, зарегистрированные, заблокированные;
// карточка клиента и уведомление о новом устройстве. Только отображение (данные — show/ip/hotspot).

import (
	"fmt"
	"strings"
)

// PrivateMAC — «приватный» (локально администрируемый, случайный) MAC: бит 0x02 первого октета.
func PrivateMAC(mac string) bool {
	if len(mac) < 2 {
		return false
	}
	var b byte
	for _, ch := range []byte(strings.ToLower(mac[:2])) {
		switch {
		case ch >= '0' && ch <= '9':
			b = b<<4 | (ch - '0')
		case ch >= 'a' && ch <= 'f':
			b = b<<4 | (ch - 'a' + 10)
		default:
			return false
		}
	}
	return b&0x02 != 0
}

// Секции списков клиентов.
const (
	SecUnreg   = "u" // не зарегистрированные
	SecReg     = "r" // зарегистрированные
	SecBlocked = "b" // заблокированные (доступ в интернет запрещён правилом)
)

func SectionOf(c Client) string {
	switch {
	case c.Access == "deny":
		return SecBlocked
	case c.Known:
		return SecReg
	}
	return SecUnreg
}

func SectionTitle(sec string) string {
	switch sec {
	case SecUnreg:
		return "🆕 Незарегистрированные"
	case SecBlocked:
		return "⛔️ Заблокированные"
	}
	return "✅ Зарегистрированные"
}

// AnnotateBands дописывает Wi-Fi клиентам диапазон по точке доступа (WifiMasterN/AccessPointM → радиомодуль).
func AnnotateBands(cl []Client, ifaces []byte) {
	band := map[string]string{}
	for _, r := range ParseRadios(ifaces) {
		band[r.ID] = r.Band
	}
	for i := range cl {
		c := &cl[i]
		if c.AP == "" {
			continue
		}
		if id, _, ok := strings.Cut(c.AP, "/"); ok {
			if b := band[id]; b != "" {
				c.Band = b
			} else if id == "WifiMaster0" || id == "WifiMaster1" {
				c.Band = map[string]string{"WifiMaster0": "2,4 ГГц", "WifiMaster1": "5 ГГц"}[id]
			}
		}
	}
}

var priorityNames = map[int]string{1: "Наивысший", 2: "Критический", 3: "Высокий", 4: "Выше среднего", 5: "Средний", 6: "Нормальный", 7: "Низкий"}

// PriorityName — «6 Нормальный (по умолчанию)».
func PriorityName(p int) string {
	if p <= 0 {
		p = 6
	}
	s := fmt.Sprintf("%d %s", p, priorityNames[p])
	if p == 6 {
		s += " (по умолчанию)"
	}
	return s
}

// ConnShort — короткая «подключение»: «5 ГГц», «порт 1», «Wi-Fi».
func ConnShort(c Client) string {
	switch {
	case c.Wifi && c.Band != "":
		return c.Band
	case c.Wifi:
		return "Wi-Fi"
	case c.Port != "":
		return "порт " + c.Port
	}
	return "кабель"
}

// ConnLong — «Wi-Fi 5 ГГц · HomeWiFi» / «По проводу · порт 1 · 1000 Мбит/с».
func ConnLong(c Client) string {
	if c.Wifi {
		s := "Wi-Fi"
		if c.Band != "" {
			s += " " + c.Band
		}
		if c.SSID != "" {
			s += " · " + c.SSID
		}
		return s
	}
	s := "По проводу"
	if c.Port != "" {
		s += " · порт " + c.Port
	}
	if c.Rate != "" {
		s += " · " + c.Rate
	}
	return s
}

func segName(c Client) string {
	if c.SegID == "Bridge0" {
		return "Основной"
	}
	return c.Segment
}

func policyTitle(c Client, titles map[string]string) string {
	switch {
	case c.Access == "deny":
		return "Без доступа в интернет"
	case c.Policy == "":
		return ""
	}
	if t := titles[c.Policy]; t != "" {
		return t
	}
	return c.Policy
}

func traffic(c Client) string {
	if c.RxBytes <= 0 && c.TxBytes <= 0 {
		return ""
	}
	return "↓" + Bytes(c.RxBytes) + " ↑" + Bytes(c.TxBytes)
}

// ClientLine — две короткие строки: имя и соединение, затем адрес, трафик, политика (если не по умолчанию).
func ClientLine(c Client, n int, titles map[string]string) string {
	head := fmt.Sprintf("%d. %s <b>%s</b>", n, ClientIcon(c), Esc(c.Title()))
	if c.Online {
		head += " · " + Esc(ConnShort(c))
	}
	if c.Private && !c.Known {
		head += " 🕶"
	}
	var det []string
	if c.IP != "" {
		det = append(det, Esc(c.IP))
	}
	if t := traffic(c); t != "" {
		det = append(det, t)
	}
	if p := policyTitle(c, titles); p != "" {
		det = append(det, "🛡 "+Esc(p))
	}
	if len(det) == 0 {
		return head
	}
	return head + "\n    " + strings.Join(det, " · ")
}

// ListPage — страница списка клиентов.
type ListPage struct {
	Text          string
	Idx           []int // индексы показанных клиентов в исходном срезе
	Page, Pages   int
	Online, Total int // «В сети: Online/Total» по всей секции (без учёта фильтра)
}

// ClientList строит страницу секции sec. onlyOnline скрывает клиентов не в сети.
func ClientList(cl []Client, sec string, onlyOnline bool, page, per int, titles map[string]string) ListPage {
	var lp ListPage
	var sel []int
	for i, c := range cl {
		if SectionOf(c) != sec {
			continue
		}
		lp.Total++
		if c.Online {
			lp.Online++
		}
		if onlyOnline && !c.Online {
			continue
		}
		sel = append(sel, i)
	}
	if per <= 0 {
		per = 6
	}
	lp.Pages = max(1, (len(sel)+per-1)/per)
	if page < 0 || page >= lp.Pages {
		page = 0
	}
	lp.Page = page
	var d Doc
	d.Raw(fmt.Sprintf("<b>%s</b> · В сети: <b>%d/%d</b>", Esc(SectionTitle(sec)), lp.Online, lp.Total))
	if onlyOnline {
		d.Raw("<i>показаны только в сети</i>")
	}
	if len(sel) == 0 {
		d.Blank()
		switch {
		case lp.Total == 0:
			d.Raw("Список пуст.")
		default:
			d.Raw("Никого в сети. Нажмите «Показать не в сети».")
		}
	}
	d.Blank()
	end := min(len(sel), (page+1)*per)
	for k := page * per; k < end; k++ {
		d.Raw(ClientLine(cl[sel[k]], k+1, titles))
		lp.Idx = append(lp.Idx, sel[k])
	}
	if lp.Pages > 1 {
		d.Raw(fmt.Sprintf("<i>стр. %d из %d</i>", page+1, lp.Pages))
	}
	if sec == SecUnreg {
		d.Blank()
		d.Raw("<i>🕶 — приватный MAC: такие клиенты сами не регистрируются.</i>")
	}
	lp.Text = d.String()
	return lp
}

// ClientCard — карточка клиента («Дополнительные сведения» веб-интерфейса + настройки).
func ClientCard(c Client) string { return ClientCardX(c, nil, "") }

// ClientCardX — карточка с названиями политик и (необязательно) строкой UPnP.
func ClientCardX(c Client, titles map[string]string, upnp string) string {
	var d Doc
	d.Title(ClientIcon(c) + " " + c.Title())
	status := "не в сети"
	if c.Online {
		status = "в сети"
	}
	reg := "не зарегистрирован"
	switch {
	case c.Access == "deny":
		reg = "заблокирован"
	case c.Known:
		reg = "зарегистрирован"
	}
	d.Raw(Esc(status) + " · " + Esc(reg))
	d.Blank()
	d.KV("Имя устройства", firstNonEmpty(c.Hostname, c.Title()))
	d.KV("Подключение", ConnLong(c))
	if c.Wifi {
		var det []string
		if c.Mode != "" {
			det = append(det, c.Mode)
		}
		if c.Security != "" {
			det = append(det, c.Security)
		}
		if c.Rate != "" {
			det = append(det, c.Rate)
		}
		if c.RSSI != "" {
			det = append(det, c.RSSI+" дБм")
		}
		if len(det) > 0 {
			d.Raw("    " + Esc(strings.Join(det, " · ")))
		}
	}
	mac := "<code>" + Esc(c.MAC) + "</code>"
	if c.Private {
		mac += " 🕶"
	}
	d.Raw("MAC: " + mac)
	if c.Private {
		d.Raw("<i>🕶 Приватный MAC: у устройства включён случайный адрес — он может меняться, и клиент не зарегистрируется сам.</i>")
	}
	if c.IP != "" {
		ip := "<code>" + Esc(c.IP) + "</code>"
		if c.IPv6 > 0 {
			ip += fmt.Sprintf(" · IPv6: %d", c.IPv6)
		}
		d.Raw("IP: " + ip)
	}
	if len(c.IPs) > 1 {
		d.KV("Другие IP", strings.Join(c.IPs[1:], ", "))
	}
	if c.Uptime > 0 {
		d.KV("В сети", Uptime(c.Uptime))
	}
	d.KV("Сегмент", segName(c))
	if c.RxBytes > 0 || c.TxBytes > 0 {
		d.Raw("Отправлено клиентом: <b>" + Esc(Bytes(c.TxBytes)) + "</b>")
		d.Raw("Принято клиентом: <b>" + Esc(Bytes(c.RxBytes)) + "</b>")
	}
	d.Blank()
	pol := policyTitle(c, titles)
	if pol == "" {
		pol = "по умолчанию"
	}
	d.KV("Политика доступа", pol)
	if c.Known {
		d.KV("Приоритет трафика", PriorityName(c.Priority))
		if c.Schedule != "" {
			d.KV("Расписание", c.Schedule)
		}
		if c.LimitRx > 0 || c.LimitTx > 0 {
			d.KV("Ограничение скорости", LimitText(c.LimitRx, c.LimitTx))
		}
	}
	if upnp != "" {
		d.Raw(upnp)
	}
	return d.String()
}

// LimitText — «5 Мбит/с» или «↓5 Мбит/с ↑1 Мбит/с».
func LimitText(rx, tx float64) string {
	if rx <= 0 && tx <= 0 {
		return "выкл"
	}
	if rx == tx || tx <= 0 {
		return Bits(rx * 1000)
	}
	return "↓" + Bits(rx*1000) + " ↑" + Bits(tx*1000)
}

// ClientNotice — информация о клиенте в уведомлении «🆕 Новое устройство».
func ClientNotice(c Client) string {
	var d Doc
	d.Raw("🆕 <b>Новое устройство</b>")
	d.Raw("<b>" + Esc(c.Title()) + "</b>")
	if c.Hostname != "" && c.Hostname != c.Title() {
		d.KV("Имя устройства", c.Hostname)
	}
	d.KV("Подключение", ConnLong(c))
	mac := "<code>" + Esc(c.MAC) + "</code>"
	if c.Private {
		mac += " 🕶"
	}
	d.Raw("MAC: " + mac)
	if c.Private {
		d.Raw("<i>🕶 Приватный MAC — адрес случайный и может меняться.</i>")
	}
	if c.IP != "" {
		d.Raw("IP: <code>" + Esc(c.IP) + "</code>")
	}
	if c.Uptime > 0 {
		d.KV("В сети", Uptime(c.Uptime))
	}
	if c.Known {
		d.Raw("✅ Уже зарегистрирован")
	} else {
		d.Raw("Не зарегистрирован")
	}
	return d.String()
}

// ClientUPnP — строки правил UPnP (show/upnp/redirect), ведущих на ip клиента; пусто, если ip неизвестен.
func ClientUPnP(raw []byte, ip string) []string {
	if ip == "" {
		return nil
	}
	var out []string
	for _, m := range rows(Parse(raw), "redirect", "redirects", "mapping") {
		dst := firstNonEmpty(str(get(m, "destination", "to", "dst")), str(get(m, "target")))
		if !strings.HasPrefix(dst, ip+":") && dst != ip {
			if f := str(get(m, "address", "ip")); f != ip {
				continue
			}
		}
		line := strings.ToUpper(firstNonEmpty(str(get(m, "protocol", "proto")), "?"))
		if p := str(get(m, "port", "dport", "external-port")); p != "" {
			line += " " + p
		}
		line += " → " + firstNonEmpty(dst, ip)
		if d := str(get(m, "description")); d != "" {
			line += " (" + d + ")"
		}
		out = append(out, line)
	}
	return out
}
