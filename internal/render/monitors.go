package render

// Экраны раздела «📊 Статус» как в веб-интерфейсе KeeneticOS 5.1: Системный монитор, Монитор трафика,
// Монитор Wi-Fi. Только чтение (GET /rci/show/...). Разбор терпимый: незнакомые поля пропускаются.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Bar — полоска заполнения pct% из w клеток.
func Bar(pct float64, w int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	n := int(math.Round(pct / 100 * float64(w)))
	return strings.Repeat("▓", n) + strings.Repeat("░", w-n)
}

func ruNum(f float64, prec int) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', prec, 64), ".", ",", 1)
}

// Bits — скорость в бит/с, как в веб-интерфейсе: «43,9 кбит/с».
func Bits(bps float64) string {
	switch {
	case bps >= 1e9:
		return ruNum(bps/1e9, 2) + " Гбит/с"
	case bps >= 1e6:
		return ruNum(bps/1e6, 1) + " Мбит/с"
	case bps >= 1e3:
		return ruNum(bps/1e3, 1) + " кбит/с"
	}
	return fmt.Sprintf("%.0f бит/с", bps)
}

// Bytes — объём: «2,23 ГБ».
func Bytes(b float64) string {
	switch {
	case b >= 1<<40:
		return ruNum(b/(1<<40), 2) + " ТБ"
	case b >= 1<<30:
		return ruNum(b/(1<<30), 2) + " ГБ"
	case b >= 1<<20:
		return ruNum(b/(1<<20), 1) + " МБ"
	case b >= 1<<10:
		return ruNum(b/(1<<10), 1) + " КБ"
	}
	return fmt.Sprintf("%.0f Б", b)
}

// Band — диапазон Wi-Fi по номеру канала.
func Band(channel float64) string {
	switch {
	case channel <= 0:
		return ""
	case channel <= 14:
		return "2,4 ГГц"
	case channel >= 181: // 6 ГГц (каналы 1–233 пересекаются; Keenetic 5 ГГц не выше 177)
		return "6 ГГц"
	}
	return "5 ГГц"
}

// IfStat — счётчики интерфейса (show/interface/stat) и скорости между двумя замерами.
type IfStat struct {
	RxBytes, TxBytes float64
	RxBps, TxBps     float64
	HasRate          bool
}

// ParseIfStat — show/interface/stat?name=…: rxbytes/txbytes (на 5.1 не проверено — поля ищутся терпимо).
func ParseIfStat(raw []byte) (IfStat, bool) {
	v := Parse(raw)
	if v == nil {
		return IfStat{}, false
	}
	rx, ok1 := num(deep(v, "rxbytes", "rx-bytes", "rx_bytes"))
	tx, ok2 := num(deep(v, "txbytes", "tx-bytes", "tx_bytes"))
	s := IfStat{RxBytes: rx, TxBytes: tx}
	if r, ok := num(deep(v, "rxspeed", "rx-speed", "rxrate")); ok {
		s.RxBps, s.HasRate = r, true
		if t, ok := num(deep(v, "txspeed", "tx-speed", "txrate")); ok {
			s.TxBps = t
		}
	}
	return s, ok1 || ok2
}

// Conn — интернет-подключение (интерфейс с security-level public / global).
type Conn struct {
	ID, Title, Kind, Addr, Mask, GW string
	Up, Default                     bool
	Uptime                          float64
	RSSI, Rate, BW                  string
	Mode, SSID                      string
}

var kindNames = map[string]string{
	"GigabitEthernet": "Ethernet", "FastEthernet": "Ethernet", "PPPoE": "PPPoE", "PPTP": "PPTP", "L2TP": "L2TP",
	"OpenVPN": "OpenVPN", "Wireguard": "WireGuard", "UsbModem": "USB-модем", "UsbLte": "USB-модем", "Yota": "USB-модем",
	"SSTP": "SSTP", "IPIP": "IPIP", "Vlan": "VLAN",
}

// ParseConns — подключения к интернету из show/interface.
func ParseConns(raw []byte) []Conn {
	var out []Conn
	for _, m := range rows(Parse(raw), "interface") {
		typ := str(get(m, "type"))
		if typ == "Port" || typ == "WifiMaster" || typ == "AccessPoint" || typ == "Bridge" {
			continue
		}
		public := str(get(m, "security-level")) == "public"
		global, _ := yes(get(m, "global"))
		if !public && !global {
			continue
		}
		c := Conn{ID: firstNonEmpty(str(get(m, "id")), str(get(m, "_key"))), Mode: str(get(m, "mode")), SSID: str(get(m, "ssid"))}
		c.Title = firstNonEmpty(str(get(m, "description")), str(get(m, "interface-name")), c.ID)
		c.Kind = kindNames[typ]
		if typ == "WifiStation" {
			ch, _ := num(get(m, "channel"))
			c.Kind = strings.TrimSpace("Wi-Fi " + Band(ch))
		}
		if c.Kind == "" {
			c.Kind = typ
		}
		c.Up, _ = yes(get(m, "connected"))
		if _, known := yes(get(m, "connected")); !known {
			c.Up, _ = yes(get(m, "link"))
		}
		c.Default, _ = yes(get(m, "defaultgw"))
		if a := str(get(m, "address")); a != "0.0.0.0" {
			c.Addr = a
		}
		c.Mask = str(get(m, "mask"))
		c.Uptime, _ = num(get(m, "uptime"))
		if r := str(get(m, "rssi")); r != "" {
			c.RSSI = r + " дБм"
		}
		if r, ok := num(get(m, "rate")); ok && r > 0 {
			c.Rate = fmt.Sprintf("%.0f Мбит/с", r)
		}
		if bw := str(get(m, "bw")); bw != "" {
			c.BW = bw + " МГц"
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Default != out[j].Default {
			return out[i].Default
		}
		if out[i].Up != out[j].Up {
			return out[i].Up
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Port — сетевой порт (type Port в show/interface).
type Port struct {
	Label, Speed, Duplex string
	Up                   bool
}

func ParsePorts(raw []byte) []Port {
	var out []Port
	for _, m := range rows(Parse(raw), "interface") {
		if str(get(m, "type")) != "Port" {
			continue
		}
		p := Port{Label: firstNonEmpty(str(get(m, "label")), str(get(m, "interface-name")), str(get(m, "_key"))),
			Speed: str(get(m, "speed")), Duplex: str(get(m, "duplex"))}
		p.Up, _ = yes(get(m, "link"))
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, e1 := strconv.Atoi(out[i].Label)
		b, e2 := strconv.Atoi(out[j].Label)
		if e1 == nil && e2 == nil {
			return a < b
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func (p Port) short() string {
	if !p.Up {
		return p.Label + " —"
	}
	sp := p.Speed
	switch sp {
	case "1000":
		sp = "1G"
	case "2500":
		sp = "2.5G"
	case "10000":
		sp = "10G"
	case "100":
		sp = "100M"
	case "10":
		sp = "10M"
	}
	d := ""
	if strings.HasPrefix(strings.ToLower(p.Duplex), "full") {
		d = " FDX"
	} else if p.Duplex != "" {
		d = " HDX"
	}
	return p.Label + " " + sp + d
}

// Radio — радиомодуль Wi-Fi (WifiMaster) и его точки доступа.
type Radio struct {
	ID, Band, BW string
	Channel      float64
	Up           bool
	Temp         string
	Load         string // загрузка канала, если роутер её отдаёт
	SSIDs        []string
	Clients      int
}

func ParseRadios(raw []byte) []Radio {
	rs := rows(Parse(raw), "interface")
	var out []Radio
	for _, m := range rs {
		if str(get(m, "type")) != "WifiMaster" {
			continue
		}
		r := Radio{ID: firstNonEmpty(str(get(m, "id")), str(get(m, "_key")))}
		r.Channel, _ = num(get(m, "channel"))
		r.Band = Band(r.Channel)
		if bw := str(get(m, "bandwidth")); bw != "" {
			r.BW = strings.TrimSuffix(bw, " МГц") + " МГц"
		}
		r.Up, _ = yes(get(m, "state"))
		if t := str(get(m, "temperature")); t != "" && t != "0" {
			r.Temp = t + "°C"
		}
		if l, ok := num(get(m, "channel-load", "chan-load", "load", "utilization", "busy")); ok {
			r.Load = fmt.Sprintf("%.0f%%", l)
		}
		for _, a := range rs {
			id := firstNonEmpty(str(get(a, "id")), str(get(a, "_key")))
			if str(get(a, "type")) == "AccessPoint" && strings.HasPrefix(id, r.ID+"/") {
				if up, _ := yes(get(a, "state")); up {
					if s := str(get(a, "ssid")); s != "" {
						r.SSIDs = append(r.SSIDs, s)
					}
				}
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out
}

// Segment — сегмент сети (Bridge): клиенты по Wi-Fi и проводные.
type Segment struct {
	ID, Title   string
	Wifi, Wired int
	SSIDs       []string
}

// HostT — устройство с объёмом трафика (show/ip/hotspot: rxbytes/txbytes).
type HostT struct {
	MAC, Name, IP, Seg string
	Rx, Tx             float64
	Online, Wifi       bool
	RSSI               float64
	HasRSSI            bool
	AP, Mode           string
	Rate               string
	Uptime             float64
}

// ParseHostsT — устройства с трафиком; записи одного MAC (разные IP) складываются.
func ParseHostsT(raw []byte) []HostT {
	idx := map[string]int{}
	var out []HostT
	for _, m := range rows(Parse(raw), "host", "hosts") {
		mac := strings.ToLower(firstNonEmpty(str(get(m, "mac")), str(get(m, "_key"))))
		if mac == "" {
			continue
		}
		h := HostT{MAC: mac, Name: clientName(str(get(m, "name")), str(get(m, "hostname"))), IP: str(get(m, "ip"))}
		if h.IP == "0.0.0.0" {
			h.IP = ""
		}
		if ifc := asObj(get(m, "interface")); ifc != nil {
			h.Seg = str(get(ifc, "id"))
		} else {
			h.Seg = str(get(m, "interface"))
		}
		h.Rx, _ = num(get(m, "rxbytes"))
		h.Tx, _ = num(get(m, "txbytes"))
		act, known := yes(get(m, "active"))
		if !known {
			act, _ = yes(get(m, "link"))
		}
		h.Online = act
		h.AP = str(get(m, "ap"))
		h.RSSI, h.HasRSSI = num(get(m, "rssi"))
		h.Wifi = h.AP != "" || h.HasRSSI || str(get(m, "ssid")) != ""
		h.Mode = str(get(m, "mode"))
		if r, ok := num(get(m, "txrate")); ok && r > 0 {
			h.Rate = fmt.Sprintf("%.0f Мбит/с", r)
		}
		h.Uptime, _ = num(get(m, "uptime"))
		if i, ok := idx[mac]; ok {
			o := &out[i]
			o.Rx += h.Rx
			o.Tx += h.Tx
			o.Online = o.Online || h.Online
			if o.IP == "" {
				o.IP = h.IP
			}
			if o.Name == "" || o.Name == o.IP {
				o.Name = h.Name
			}
			if !o.Wifi && h.Wifi {
				o.Wifi, o.AP, o.RSSI, o.HasRSSI, o.Mode, o.Rate = true, h.AP, h.RSSI, h.HasRSSI, h.Mode, h.Rate
			}
			continue
		}
		idx[mac] = len(out)
		out = append(out, h)
	}
	return out
}

func (h HostT) Title() string { return firstNonEmpty(h.Name, h.IP, h.MAC) }

// ParseSegments — сегменты (Bridge) с числом клиентов онлайн и SSID.
func ParseSegments(ifaces []byte, hosts []HostT) []Segment {
	rs := rows(Parse(ifaces), "interface")
	var out []Segment
	for _, m := range rs {
		if str(get(m, "type")) != "Bridge" {
			continue
		}
		s := Segment{ID: firstNonEmpty(str(get(m, "id")), str(get(m, "_key")))}
		s.Title = firstNonEmpty(str(get(m, "description")), str(get(m, "interface-name")), s.ID)
		for _, a := range rs {
			if str(get(a, "type")) == "AccessPoint" && str(get(a, "group")) == s.ID {
				if up, _ := yes(get(a, "state")); up {
					if ss := str(get(a, "ssid")); ss != "" && !contains(s.SSIDs, ss) {
						s.SSIDs = append(s.SSIDs, ss)
					}
				}
			}
		}
		for _, h := range hosts {
			if h.Online && h.Seg == s.ID {
				if h.Wifi {
					s.Wifi++
				} else {
					s.Wired++
				}
			}
		}
		out = append(out, s)
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// SysMonData — источники «Системного монитора».
type SysMonData struct {
	System, Version, Ifaces, Internet, Hotspot []byte
	IfStats                                    map[string]IfStat // id интерфейса → счётчики/скорости
	Now                                        string            // текущее время роутера
	Flash                                      string            // строка о накопителе Entware (готовая, HTML)
}

// SysMonitor — карточка «🖥 Системный монитор»: интернет и подключения, система, о системе, сети, порты.
func SysMonitor(d SysMonData) string {
	var doc Doc
	doc.Title("🖥 Системный монитор")

	// Интернет
	doc.Blank()
	in := ParseInternet(d.Internet)
	switch {
	case !in.HasInternet:
		doc.Raw("🌍 <b>Интернет</b>: нет данных")
	case in.Internet:
		doc.Raw("🌍 <b>Интернет</b>: ✅ есть")
	default:
		doc.Raw("🌍 <b>Интернет</b>: ❌ нет")
	}
	for _, c := range ParseConns(d.Ifaces) {
		icon := "⚪️"
		state := "не подключено"
		if c.Up {
			icon, state = "✅", "подключено"
		}
		role := "резервное"
		if c.Default {
			role = "основное"
		}
		line := fmt.Sprintf("%s <b>%s</b> · %s · %s, %s", icon, Esc(c.Title), Esc(c.Kind), role, state)
		if c.Up && c.Uptime > 0 {
			line += " " + Esc(Uptime(c.Uptime))
		}
		doc.Raw(line)
		var det []string
		if c.Addr != "" {
			det = append(det, "IP "+code(c.Addr))
		}
		if c.RSSI != "" {
			det = append(det, "сигнал "+Esc(c.RSSI))
		}
		if c.Mode != "" || c.BW != "" || c.Rate != "" {
			det = append(det, Esc(strings.TrimSpace(strings.Join([]string{c.Mode, c.BW, c.Rate}, " "))))
		}
		if len(det) > 0 {
			doc.Raw("   " + strings.Join(det, " · "))
		}
		if st, ok := d.IfStats[c.ID]; ok {
			s := ""
			if st.HasRate {
				s = "↓ " + Bits(st.RxBps) + "  ↑ " + Bits(st.TxBps) + " · "
			}
			doc.Raw("   " + Esc(s+"принято "+Bytes(st.RxBytes)+", отправлено "+Bytes(st.TxBytes)))
		}
	}

	// Система
	doc.Blank()
	doc.Raw("⚙️ <b>Система</b>")
	s := ParseSystem(d.System)
	var tab []string
	if s.HasCPU {
		tab = append(tab, fmt.Sprintf("ЦП  %s %3.0f%%", Bar(s.CPU, 10), s.CPU))
	}
	if s.HasMem {
		tab = append(tab, fmt.Sprintf("ОЗУ %s %3d%% (%d / %d МБ)", Bar(float64(s.MemPct), 10), s.MemPct, s.MemUsedMB, s.MemTotalMB))
	}
	if len(tab) > 0 {
		doc.Raw("<code>" + Esc(strings.Join(tab, "\n")) + "</code>")
	}
	if s.HasUp {
		doc.KV("Время работы", Uptime(s.UptimeSec))
	}
	doc.KV("Текущее время", d.Now)
	if s.hasConn && s.ConnTotal > 0 {
		doc.KV("Активные соединения", fmt.Sprintf("%d / %d", s.ConnUsed, s.ConnTotal))
	}

	// О системе
	if v := ParseVersion(d.Version); v.Fw() != "" || v.Model != "" {
		line := "ℹ️ KeeneticOS " + Esc(firstNonEmpty(v.Release, v.Fw()))
		if v.Model != "" {
			line += " · " + Esc(v.Model)
		}
		doc.Raw(line)
	}

	// Мои сети
	hosts := ParseHostsT(d.Hotspot)
	segs := ParseSegments(d.Ifaces, hosts)
	radios := ParseRadios(d.Ifaces)
	if len(segs) > 0 || len(radios) > 0 {
		doc.Blank()
		doc.Raw("🏠 <b>Мои сети и Wi-Fi</b>")
		for _, sg := range segs {
			line := fmt.Sprintf("• %s: Wi-Fi %d, проводные %d", Esc(sg.Title), sg.Wifi, sg.Wired)
			if len(sg.SSIDs) > 0 {
				line += " · " + Esc(strings.Join(sg.SSIDs, ", "))
			}
			doc.Raw(line)
		}
		var rl []string
		for _, r := range radios {
			if r.Up {
				rl = append(rl, fmt.Sprintf("%s: канал %.0f", r.Band, r.Channel))
			} else {
				rl = append(rl, r.Band+": выключен")
			}
		}
		if len(rl) > 0 {
			doc.Raw("📶 " + Esc(strings.Join(rl, " · ")))
		}
	}

	// Порты
	if ps := ParsePorts(d.Ifaces); len(ps) > 0 {
		var l []string
		for _, p := range ps {
			l = append(l, p.short())
		}
		doc.Raw("🔌 Порты: <code>" + Esc(strings.Join(l, " · ")) + "</code>")
	}
	if d.Flash != "" {
		doc.Raw(d.Flash)
	}
	return doc.String()
}

// TrafficData — источники «Монитора трафика». Prev/DT — предыдущий замер (для скоростей).
type TrafficData struct {
	Cur, Prev []HostT
	DT        float64 // секунд между замерами (0 — скорости неизвестны)
	Mode      string  // "s" — по скорости, "v" — по объёму
	Limit     int
	Conns     []Conn
	IfStats   map[string]IfStat
}

type hostRate struct {
	h      HostT
	rx, tx float64 // бит/с или байты
}

// TrafficMonitor — карточка «📈 Монитор трафика»: топ устройств по скорости (за последние секунды) или по объёму.
func TrafficMonitor(d TrafficData) (string, bool) {
	var doc Doc
	doc.Title("📈 Монитор трафика")
	// интернет-подключения
	for _, c := range d.Conns {
		if st, ok := d.IfStats[c.ID]; ok && c.Up {
			line := "🌍 " + Esc(c.Title) + ": "
			if st.HasRate {
				line += Esc("↓ "+Bits(st.RxBps)+"  ↑ "+Bits(st.TxBps)) + " · "
			}
			line += Esc("всего ↓ " + Bytes(st.RxBytes) + " ↑ " + Bytes(st.TxBytes))
			doc.Raw(line)
		}
	}
	prev := map[string]HostT{}
	for _, h := range d.Prev {
		prev[h.MAC] = h
	}
	var list []hostRate
	var sumRx, sumTx float64
	speed := d.Mode != "v"
	for _, h := range d.Cur {
		r := hostRate{h: h}
		if speed {
			p, ok := prev[h.MAC]
			if !ok || d.DT <= 0 {
				continue
			}
			r.rx = math.Max(0, h.Rx-p.Rx) * 8 / d.DT
			r.tx = math.Max(0, h.Tx-p.Tx) * 8 / d.DT
		} else {
			r.rx, r.tx = h.Rx, h.Tx
		}
		if r.rx+r.tx <= 0 && !(speed && h.Online) {
			continue
		}
		sumRx += r.rx
		sumTx += r.tx
		list = append(list, r)
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i].rx+list[i].tx, list[j].rx+list[j].tx
		if a != b {
			return a > b
		}
		return strings.ToLower(list[i].h.Title()) < strings.ToLower(list[j].h.Title())
	})
	doc.Blank()
	if speed {
		if d.DT <= 0 {
			doc.Raw("⚡ <b>Скорость</b>: нужен второй замер — нажмите 🔄 Обновить.")
			return doc.String(), false
		}
		doc.Raw(fmt.Sprintf("⚡ <b>Скорость</b> за последние %.0f с · всего ↓ %s ↑ %s", d.DT, Esc(Bits(sumRx)), Esc(Bits(sumTx))))
	} else {
		doc.Raw("📦 <b>Объём</b> с момента подключения · всего ↓ " + Esc(Bytes(sumRx)) + " ↑ " + Esc(Bytes(sumTx)))
	}
	if len(list) == 0 {
		doc.Raw("Нет данных: устройства не передают трафик (или роутер не отдаёт счётчики).")
		return doc.String(), false
	}
	limit := d.Limit
	if limit <= 0 {
		limit = 5
	}
	more := len(list) > limit
	if more {
		list = list[:limit]
	}
	tab := [][]string{{"Устройство", "↓", "↑"}}
	for _, r := range list {
		f := Bits
		if !speed {
			f = Bytes
		}
		name := r.h.Title()
		if !r.h.Online {
			name += " (офлайн)"
		}
		tab = append(tab, []string{name, f(r.rx), f(r.tx)})
	}
	doc.Pre([]int{18, 12, 12}, tab)
	return doc.String(), more
}

// SignalBars — уровень сигнала полосками (без эмодзи: они ломают выравнивание моноширинной таблицы).
func SignalBars(rssi float64) string {
	switch {
	case rssi >= -55:
		return "▂▄▆█"
	case rssi >= -65:
		return "▂▄▆_"
	case rssi >= -75:
		return "▂▄__"
	}
	return "▂___"
}

// WifiData — источники «Монитора Wi-Fi».
type WifiData struct {
	Ifaces, Assoc, Hotspot []byte
	Limit                  int
}

// wifiClients — клиенты Wi-Fi: show/associations (станции), имена — из show/ip/hotspot; запасной путь — hotspot.
func wifiClients(d WifiData) []HostT {
	hosts := ParseHostsT(d.Hotspot)
	byMAC := map[string]HostT{}
	for _, h := range hosts {
		byMAC[h.MAC] = h
	}
	var out []HostT
	for _, m := range rows(Parse(d.Assoc), "station", "stations", "associations") {
		mac := strings.ToLower(firstNonEmpty(str(get(m, "mac")), str(get(m, "_key"))))
		if mac == "" {
			continue
		}
		h := byMAC[mac]
		h.MAC, h.Wifi, h.Online = mac, true, true
		h.AP = firstNonEmpty(str(get(m, "ap")), str(get(m, "interface")), h.AP)
		if r, ok := num(get(m, "rssi")); ok {
			h.RSSI, h.HasRSSI = r, true
		}
		if r, ok := num(get(m, "txrate", "rate")); ok && r > 0 {
			h.Rate = fmt.Sprintf("%.0f Мбит/с", r)
		}
		h.Mode = firstNonEmpty(str(get(m, "mode")), h.Mode)
		if u, ok := num(get(m, "uptime")); ok {
			h.Uptime = u
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		for _, h := range hosts {
			if h.Wifi && h.Online {
				out = append(out, h)
			}
		}
	}
	return out
}

// WifiMonitor — карточка «📶 Монитор Wi-Fi»: по диапазонам канал, ширина, клиенты, температура; клиенты с сигналом.
func WifiMonitor(d WifiData) (string, bool) {
	var doc Doc
	doc.Title("📶 Монитор Wi-Fi")
	radios := ParseRadios(d.Ifaces)
	cl := wifiClients(d)
	for i := range radios {
		for _, c := range cl {
			if strings.HasPrefix(c.AP, radios[i].ID+"/") || c.AP == radios[i].ID {
				radios[i].Clients++
			}
		}
	}
	noLoad := false
	for _, r := range radios {
		doc.Blank()
		if !r.Up {
			doc.Raw("⚪️ <b>" + Esc(r.Band) + "</b>: выключен")
			continue
		}
		doc.Raw(fmt.Sprintf("📡 <b>%s</b>: канал <b>%.0f</b>, полоса %s, клиентов <b>%d</b>", Esc(r.Band), r.Channel, Esc(firstNonEmpty(r.BW, "?")), r.Clients))
		var det []string
		if r.Load != "" {
			det = append(det, "загруженность канала "+r.Load)
		} else {
			noLoad = true
		}
		if r.Temp != "" {
			det = append(det, "🌡 "+r.Temp)
		}
		if len(r.SSIDs) > 0 {
			det = append(det, "сети: "+strings.Join(r.SSIDs, ", "))
		}
		if len(det) > 0 {
			doc.Raw("   " + Esc(strings.Join(det, " · ")))
		}
	}
	if len(radios) == 0 {
		doc.Raw("Радиомодули Wi-Fi не найдены.")
	}
	if noLoad {
		doc.Raw("<i>Загруженность канала: роутер не отдаёт её через RCI — график есть только в веб-интерфейсе.</i>")
	}
	doc.Blank()
	if len(cl) == 0 {
		doc.Raw("👥 Клиентов Wi-Fi нет.")
		return doc.String(), false
	}
	sort.SliceStable(cl, func(i, j int) bool {
		if cl[i].HasRSSI != cl[j].HasRSSI {
			return cl[i].HasRSSI
		}
		if cl[i].RSSI != cl[j].RSSI {
			return cl[i].RSSI > cl[j].RSSI
		}
		return strings.ToLower(cl[i].Title()) < strings.ToLower(cl[j].Title())
	})
	doc.Raw(fmt.Sprintf("👥 <b>Клиенты</b>: %d (по уровню сигнала)", len(cl)))
	limit := d.Limit
	if limit <= 0 {
		limit = 8
	}
	more := len(cl) > limit
	if more {
		cl = cl[:limit]
	}
	band := map[string]string{}
	for _, r := range radios {
		band[r.ID] = strings.TrimSuffix(r.Band, " ГГц")
	}
	tab := [][]string{{"Устройство", "ГГц", "Сигнал", "Мбит/с"}}
	for _, c := range cl {
		bd := ""
		if id, _, ok := strings.Cut(c.AP, "/"); ok {
			bd = band[id]
		}
		sig := "—"
		if c.HasRSSI {
			sig = fmt.Sprintf("%.0f ", c.RSSI) + SignalBars(c.RSSI)
		}
		tab = append(tab, []string{c.Title(), bd, sig, strings.TrimSuffix(c.Rate, " Мбит/с")})
	}
	doc.Pre([]int{16, 3, 9, 6}, tab)
	doc.Raw("<i>Сигнал в дБм (▂▄▆█ — отличный, ▂___ — слабый); скорость — канальная.</i>")
	return doc.String(), more
}
