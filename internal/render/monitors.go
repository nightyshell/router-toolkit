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

// Bar — полоска заполнения pct% из w квадратиков-эмодзи (v0.1.19: вместо ▓░, которые на телефоне
// переносились и выглядели неровно). Цвет заполненных клеток по загрузке: 🟩 до 70%, 🟨 70–89%, 🟥 от 90%.
// Эмодзи не требуют моноширинного шрифта, поэтому строка идёт без <code>/<pre>.
func Bar(pct float64, w int) string {
	if w <= 0 {
		return ""
	}
	if math.IsNaN(pct) || math.IsInf(pct, 0) && pct < 0 {
		pct = 0
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	n := int(math.Round(pct / 100 * float64(w)))
	n = max(0, min(n, w))
	if n == 0 && pct > 0 {
		n = 1 // ненулевая загрузка видна хотя бы одной клеткой
	}
	if n == w && pct < 100 {
		n = w - 1
	}
	fill := "🟩"
	switch {
	case pct >= 90:
		fill = "🟥"
	case pct >= 70:
		fill = "🟨"
	}
	return strings.Repeat(fill, n) + strings.Repeat("⬜", w-n)
}

// BarCells — число клеток в полосках карточек.
const BarCells = 8

func nonEmpty(v ...string) []string {
	var out []string
	for _, x := range v {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func ruNum(f float64, prec int) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', prec, 64), ".", ",", 1)
}

// oneDec — число всегда с одним знаком после запятой: «9,8», «66,0».
func oneDec(f float64) string { return ruNum(f, 1) }

// compact — число с одним знаком после запятой, без лишнего «,0»: «2,2», «38», «9,8».
func compact(f float64) string {
	if f >= 10 {
		return fmt.Sprintf("%.0f", f)
	}
	s := ruNum(f, 1)
	return strings.TrimSuffix(s, ",0")
}

// Bits — скорость в бит/с, компактно: «38 кбит/с», «3,2 Мбит/с».
func Bits(bps float64) string {
	switch {
	case bps >= 1e9:
		return compact(bps/1e9) + " Гбит/с"
	case bps >= 1e6:
		return compact(bps/1e6) + " Мбит/с"
	case bps >= 1e3:
		return compact(bps/1e3) + " кбит/с"
	}
	return fmt.Sprintf("%.0f бит/с", bps)
}

// Bytes — объём, компактно: «2,2 ГБ», «434 МБ».
func Bytes(b float64) string {
	switch {
	case b >= 1<<40:
		return compact(b/(1<<40)) + " ТБ"
	case b >= 1<<30:
		return compact(b/(1<<30)) + " ГБ"
	case b >= 1<<20:
		return compact(b/(1<<20)) + " МБ"
	case b >= 1<<10:
		return compact(b/(1<<10)) + " КБ"
	}
	return fmt.Sprintf("%.0f Б", b)
}

var flashUnits = []string{"Б", "КиБ", "МиБ", "ГиБ", "ТиБ"}

// flashUnit — значение и номер единицы для накопителя (двоичные единицы).
func flashUnit(b uint64) (float64, int) {
	f, i := float64(b), 0
	for f >= 1024 && i < len(flashUnits)-1 {
		f /= 1024
		i++
	}
	return f, i
}

// FlashLine — строка о накопителе Entware для «Системного монитора» (полоска заполнения по занятому месту).
func FlashLine(free, total uint64, readOnly bool, fs string) string {
	if readOnly {
		return "💾 <b>Entware</b> ⚠️ <b>только чтение</b> (" + Esc(fs) + ")"
	}
	pct := 0.0
	if total > 0 {
		pct = float64(total-free) * 100 / float64(total)
	}
	fv, fi := flashUnit(free)
	tv, ti := flashUnit(total)
	val := oneDec(fv) + "/" + oneDec(tv) + " " + flashUnits[ti]
	if fi != ti {
		val = oneDec(fv) + " " + flashUnits[fi] + "/" + oneDec(tv) + " " + flashUnits[ti]
	}
	if ti == 0 {
		val = fmt.Sprintf("%d/%d Б", free, total)
	}
	// Значения — на своей строке: с 8 квадратиками и «своб. …» в одной строке на телефоне «МиБ» уезжало вниз.
	return "💾 <b>Entware</b> " + Bar(pct, BarCells) + "\n   " + Esc("своб. "+val)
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

// speedText — скорость и дуплекс порта: «1G FDX».
func (p Port) speedText() string {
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
	return strings.TrimSpace(sp + d)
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
		// Короткие строки для телефона: имя · роль; тип · состояние · время; IP · сигнал;
		// стандарт · полоса · скорость; ↓/↑ скорости; принято/отправлено.
		doc.Raw(fmt.Sprintf("%s <b>%s</b> · %s", icon, Esc(c.Title), role))
		l2 := c.Kind + " · " + state
		if c.Up && c.Uptime > 0 {
			l2 += " " + Uptime(c.Uptime)
		}
		doc.Raw("   " + Esc(l2))
		var det []string
		if c.Addr != "" {
			det = append(det, "IP "+code(c.Addr))
		}
		if c.RSSI != "" {
			if v, err := strconv.ParseFloat(strings.TrimSuffix(c.RSSI, " дБм"), 64); err == nil {
				det = append(det, SignalSquares(v)+" "+Esc(c.RSSI))
			} else {
				det = append(det, "сигнал "+Esc(c.RSSI))
			}
		}
		if len(det) > 0 {
			doc.Raw("   " + strings.Join(det, " · "))
		}
		if c.Mode != "" || c.BW != "" || c.Rate != "" {
			doc.Raw("   " + Esc(strings.Join(nonEmpty(c.Mode, c.BW, c.Rate), " · ")))
		}
		if st, ok := d.IfStats[c.ID]; ok {
			if st.HasRate {
				doc.Raw("   " + Esc("↓ "+Bits(st.RxBps)+"   ↑ "+Bits(st.TxBps)))
			}
			doc.Raw("   " + Esc("принято "+Bytes(st.RxBytes)+" · отправлено "+Bytes(st.TxBytes)))
		}
	}

	// Система
	doc.Blank()
	doc.Raw("⚙️ <b>Система</b>")
	s := ParseSystem(d.System)
	if s.HasCPU {
		doc.Raw(fmt.Sprintf("<b>CPU</b> %s %.0f%%", Bar(s.CPU, BarCells), s.CPU))
	}
	if s.HasMem {
		doc.Raw(fmt.Sprintf("<b>RAM</b> %s %d%% · %d/%d МБ", Bar(float64(s.MemPct), BarCells), s.MemPct, s.MemUsedMB, s.MemTotalMB))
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
			doc.Raw(fmt.Sprintf("• <b>%s</b>", Esc(sg.Title)))
			doc.Raw(fmt.Sprintf("   Wi-Fi %d, проводные %d", sg.Wifi, sg.Wired))
			if len(sg.SSIDs) > 0 {
				doc.Raw("   сети: " + Esc(strings.Join(sg.SSIDs, ", ")))
			}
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
		var l, sp []string
		for _, p := range ps {
			sq := "⬜"
			if p.Up {
				sq = "🟩"
				if sd := p.speedText(); sd != "" {
					sp = append(sp, p.Label+" "+sd)
				}
			}
			l = append(l, Esc(p.Label)+" "+sq)
		}
		doc.Raw("🔌 <b>Порты</b>: " + strings.Join(l, "  "))
		if len(sp) > 0 {
			doc.Raw("   " + Esc(strings.Join(sp, " · ")))
		}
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
			doc.Raw("🌍 <b>" + Esc(c.Title) + "</b>")
			if st.HasRate {
				doc.Raw("   " + Esc("↓ "+Bits(st.RxBps)+"   ↑ "+Bits(st.TxBps)))
			}
			doc.Raw("   " + Esc("всего ↓ "+Bytes(st.RxBytes)+" · ↑ "+Bytes(st.TxBytes)))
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
		doc.Raw(fmt.Sprintf("⚡ <b>Скорость</b> за последние %.0f с", d.DT))
		doc.Raw("   всего ↓ " + Bits(sumRx) + " · ↑ " + Bits(sumTx))
	} else {
		doc.Raw("📦 <b>Объём</b> с момента подключения")
		doc.Raw("   всего ↓ " + Bytes(sumRx) + " · ↑ " + Bytes(sumTx))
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
	for i, r := range list {
		f := Bits
		if !speed {
			f = Bytes
		}
		name := Esc(r.h.Title())
		if !r.h.Online {
			name += " (офлайн)"
		}
		doc.Raw(fmt.Sprintf("%d. <b>%s</b>", i+1, name))
		doc.Raw("    " + Esc("↓ "+f(r.rx)+"   ↑ "+f(r.tx)))
	}
	return doc.String(), more
}

// SignalSquares — уровень сигнала Wi-Fi четырьмя квадратиками-эмодзи: 🟩🟩🟩🟩 отличный, 🟩🟩🟩⬜ хороший,
// 🟨🟨⬜⬜ средний, 🟥⬜⬜⬜ слабый.
func SignalSquares(rssi float64) string {
	switch {
	case rssi >= -55:
		return "🟩🟩🟩🟩"
	case rssi >= -65:
		return "🟩🟩🟩⬜"
	case rssi >= -75:
		return "🟨🟨⬜⬜"
	}
	return "🟥⬜⬜⬜"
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
		doc.Raw(fmt.Sprintf("📡 <b>%s</b>: канал <b>%.0f</b>, полоса %s", Esc(r.Band), r.Channel, Esc(firstNonEmpty(r.BW, "?"))))
		l2 := fmt.Sprintf("клиентов <b>%d</b>", r.Clients)
		if r.Load != "" {
			l2 += Esc(" · загруженность " + r.Load)
		} else {
			noLoad = true
		}
		if r.Temp != "" {
			l2 += " · 🌡 " + Esc(r.Temp)
		}
		doc.Raw("   " + l2)
		if len(r.SSIDs) > 0 {
			doc.Raw("   сети: " + Esc(strings.Join(r.SSIDs, ", ")))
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
	// Без моноширинной таблицы: две короткие строки на клиента.
	//   1. <b>имя</b> · 5 ГГц
	//      🟩🟩🟩🟩 -48 дБм · 866 Мбит/с
	for i, c := range cl {
		bd := ""
		if id, _, ok := strings.Cut(c.AP, "/"); ok {
			bd = band[id]
		}
		head := fmt.Sprintf("%d. <b>%s</b>", i+1, Esc(c.Title()))
		if bd != "" {
			head += " · " + Esc(bd) + " ГГц"
		}
		doc.Raw(head)
		var det []string
		if c.HasRSSI {
			det = append(det, SignalSquares(c.RSSI)+fmt.Sprintf(" %.0f дБм", c.RSSI))
		}
		if c.Rate != "" {
			det = append(det, Esc(c.Rate))
		}
		if len(det) > 0 {
			doc.Raw("    " + strings.Join(det, " · "))
		}
	}
	doc.Raw("<i>Квадратики — уровень сигнала:</i>")
	doc.Raw("<i>🟩🟩🟩🟩 отличный · 🟩🟩🟩⬜ хороший</i>")
	doc.Raw("<i>🟨🟨⬜⬜ средний · 🟥⬜⬜⬜ слабый</i>")
	doc.Raw("<i>Скорость — канальная.</i>")
	return doc.String(), more
}
