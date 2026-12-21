package render

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/textx"
)

// ---------- Система ----------

// VersionInfo — основное из show/version.
type VersionInfo struct {
	Model, Title, Release, Arch, Sandbox, HWID, Built, Vendor string
	Features, Components                                      []string
}

func splitList(v any) []string {
	switch t := v.(type) {
	case string:
		var out []string
		for _, p := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
			out = append(out, p)
		}
		return out
	case []any:
		var out []string
		for _, e := range t {
			if s := str(e); s != "" {
				out = append(out, s)
			}
		}
		return out
	case obj:
		var out []string
		for k := range t {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	return nil
}

func ParseVersion(raw []byte) VersionInfo {
	v := Parse(raw)
	var r VersionInfo
	if v == nil {
		return r
	}
	r.Model = str(deep(v, "description", "model", "device"))
	r.Title = str(deep(v, "title"))
	r.Release = str(deep(v, "release"))
	r.Arch = str(deep(v, "arch"))
	r.Sandbox = str(deep(v, "sandbox"))
	r.HWID = str(deep(v, "hw_id", "hwid"))
	r.Built = str(deep(v, "cdate", "cdw"))
	r.Vendor = str(deep(v, "manufacturer", "vendor"))
	r.Features = splitList(deep(v, "features"))
	r.Components = splitList(deep(v, "components"))
	return r
}

// Fw — короткая строка версии прошивки.
func (r VersionInfo) Fw() string {
	if r.Title != "" {
		return r.Title
	}
	return r.Release
}

func Version(raw []byte) string {
	r := ParseVersion(raw)
	var d Doc
	if Parse(raw) == nil {
		return ""
	}
	d.Title("🖥 " + firstNonEmpty(r.Model, "Роутер"))
	d.KV("Прошивка", r.Fw())
	if r.Release != "" && r.Release != r.Title {
		d.KV("Релиз", r.Release)
	}
	d.KV("Канал", r.Sandbox)
	d.KV("Архитектура", r.Arch)
	d.KV("Сборка", r.Built)
	d.KV("Код модели", r.HWID)
	d.KV("Производитель", r.Vendor)
	if n := len(r.Features); n > 0 {
		show := r.Features
		more := ""
		if n > 8 {
			show, more = show[:8], fmt.Sprintf(" и ещё %d", n-8)
		}
		d.KV("Возможности", strings.Join(show, ", ")+more)
	}
	if n := len(r.Components); n > 0 {
		d.KV("Компонентов установлено", fmt.Sprint(n))
	}
	if d.Empty() || len(d.lines) == 1 {
		return Generic(Parse(raw), 25)
	}
	return d.String()
}

// SysStats — основное из show/system.
type SysStats struct {
	CPU                                float64
	HasCPU                             bool
	MemUsedMB, MemTotalMB, MemPct      int
	HasMem                             bool
	CacheMB, BuffersMB                 int
	SwapUsedMB, SwapTotalMB            int
	ConnUsed, ConnTotal                int
	UptimeSec                          float64
	HasUp                              bool
	Host                               string
	hasCache, hasBuf, hasSwap, hasConn bool
}

func pair(v any) (a, b float64, ok bool) {
	s := str(v)
	x, y, found := strings.Cut(s, "/")
	if !found {
		return
	}
	fa, ok1 := num(x)
	fb, ok2 := num(y)
	return fa, fb, ok1 && ok2
}

// ParseSystem: память по умолчанию считается в КиБ (как /proc/meminfo) — на железе не проверено.
func ParseSystem(raw []byte) SysStats {
	v := Parse(raw)
	var s SysStats
	if v == nil {
		return s
	}
	if f, ok := num(deep(v, "cpuload", "cpu")); ok {
		s.CPU, s.HasCPU = f, true
	}
	kb := func(f float64) int { return int(f/1024 + 0.5) }
	if used, total, ok := pair(deep(v, "memory")); ok && total > 0 {
		s.MemUsedMB, s.MemTotalMB, s.HasMem = kb(used), kb(total), true
	} else if total, ok := num(deep(v, "memtotal")); ok && total > 0 {
		free, _ := num(deep(v, "memfree"))
		cache, c1 := num(deep(v, "memcache"))
		buf, c2 := num(deep(v, "membuffers"))
		used := total - free
		s.MemUsedMB, s.MemTotalMB, s.HasMem = kb(used), kb(total), true
		if c1 {
			s.CacheMB, s.hasCache = kb(cache), true
		}
		if c2 {
			s.BuffersMB, s.hasBuf = kb(buf), true
		}
	}
	if s.HasMem {
		s.MemPct = s.MemUsedMB * 100 / s.MemTotalMB
	}
	if total, ok := num(deep(v, "swaptotal")); ok {
		free, _ := num(deep(v, "swapfree"))
		s.SwapTotalMB, s.SwapUsedMB, s.hasSwap = kb(total), kb(total-free), true
	}
	if used, total, ok := pair(deep(v, "conn", "connections")); ok {
		s.ConnUsed, s.ConnTotal, s.hasConn = int(used), int(total), true
	} else if total, ok := num(deep(v, "conntotal")); ok {
		free, _ := num(deep(v, "connfree"))
		s.ConnTotal, s.ConnUsed, s.hasConn = int(total), int(total-free), true
	}
	if f, ok := num(deep(v, "uptime")); ok {
		s.UptimeSec, s.HasUp = f, true
	}
	s.Host = str(deep(v, "hostname"))
	return s
}

func System(raw []byte) string {
	s := ParseSystem(raw)
	if !s.HasCPU && !s.HasMem && !s.HasUp {
		if v := Parse(raw); v != nil {
			return Generic(v, 25)
		}
		return ""
	}
	var d Doc
	d.Title("⚙️ Нагрузка")
	if s.HasCPU {
		d.KV("Процессор", fmt.Sprintf("%.0f%%", s.CPU))
	}
	if s.HasMem {
		d.KV("Память", fmt.Sprintf("%d из %d МБ (%d%%)", s.MemUsedMB, s.MemTotalMB, s.MemPct))
		if s.hasCache || s.hasBuf {
			d.KV("Кэш / буферы", fmt.Sprintf("%d / %d МБ", s.CacheMB, s.BuffersMB))
		}
	}
	if s.hasSwap && s.SwapTotalMB > 0 {
		d.KV("Подкачка", fmt.Sprintf("%d из %d МБ", s.SwapUsedMB, s.SwapTotalMB))
	}
	if s.hasConn {
		d.KV("Соединения", fmt.Sprintf("%d из %d", s.ConnUsed, s.ConnTotal))
	}
	if s.HasUp {
		d.KV("Работает", Uptime(s.UptimeSec))
	}
	d.KV("Имя устройства", s.Host)
	return d.String()
}

// Process — строка из show/processes.
type Process struct {
	PID   string
	Comm  string
	RSSMB float64
	CPU   float64
	State string
}

func ParseProcesses(raw []byte) []Process {
	var out []Process
	for _, m := range rows(Parse(raw), "process", "processes") {
		p := Process{PID: str(get(m, "pid")), Comm: str(get(m, "comm", "name", "cmd")), State: str(get(m, "state"))}
		// KeenOS 5.1: "state": "S (sleeping)" — оставляем букву
		if st, _, ok := strings.Cut(p.State, " "); ok {
			p.State = st
		}
		if f, ok := num(get(m, "vm-rss", "vmrss", "rss")); ok {
			p.RSSMB = f / 1024 // КиБ ("708 kB")
		}
		if f, ok := num(get(m, "cpu", "cpu-usage", "cpuusage")); ok {
			p.CPU = f
		} else if f, ok := num(deep(get(m, "statistics"), "cur")); ok {
			p.CPU = f // KeenOS 5.1: statistics.cpu.cur
		}
		// В конце списка KeenOS кладёт службы NDM ("pid": -1, без comm) — это не процессы
		if p.Comm == "" || strings.HasPrefix(p.PID, "-") {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CPU != out[j].CPU {
			return out[i].CPU > out[j].CPU
		}
		return out[i].RSSMB > out[j].RSSMB
	})
	return out
}

// Processes: топ-15 по CPU/памяти; all — все (бот показывает постранично).
func Processes(raw []byte, all bool) string {
	ps := ParseProcesses(raw)
	if len(ps) == 0 {
		if v := Parse(raw); v != nil {
			return Generic(v, 30)
		}
		return ""
	}
	total := len(ps)
	if !all && len(ps) > 15 {
		ps = ps[:15]
	}
	var d Doc
	if all {
		d.Title(fmt.Sprintf("Процессы: все %d", total))
	} else {
		d.Title(fmt.Sprintf("Процессы: топ-%d из %d", len(ps), total))
	}
	tab := [][]string{{"PID", "Имя", "МБ", "CPU", "S"}}
	for _, p := range ps {
		tab = append(tab, []string{p.PID, p.Comm, fmt.Sprintf("%.1f", p.RSSMB), fmt.Sprintf("%.0f%%", p.CPU), p.State})
	}
	d.Table([]int{6, 16, 6, 5, 2}, tab)
	return d.String()
}

// ---------- Сеть ----------

// Iface — строка списка интерфейсов.
type Iface struct {
	ID, Title, Type, Addr string
	Up, Link              bool
	row                   obj
}

func ParseIfaces(raw []byte) []Iface {
	var out []Iface
	for _, m := range rows(Parse(raw), "interface") {
		id := str(get(m, "id"))
		if id == "" {
			id = str(get(m, "_key"))
		}
		if id == "" {
			continue
		}
		f := Iface{ID: id, Type: str(get(m, "type")), row: m}
		f.Title = firstNonEmpty(str(get(m, "description")), str(get(m, "interface-name")), id)
		f.Addr = str(get(m, "address", "ip"))
		if f.Addr == "0.0.0.0" {
			f.Addr = ""
		}
		st := str(get(m, "state"))
		f.Up, _ = yes(st)
		if st == "" {
			f.Up, _ = yes(get(m, "link"))
		}
		f.Link, _ = yes(get(m, "link"))
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Up != out[j].Up {
			return out[i].Up
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Field — значение поля исходной записи интерфейса (по первому найденному имени).
func (f Iface) Field(keys ...string) string { return str(get(f.row, keys...)) }

func Ifaces(raw []byte) string {
	l := ParseIfaces(raw)
	if len(l) == 0 {
		return ""
	}
	var d Doc
	d.Title(fmt.Sprintf("Интерфейсы: %d", len(l)))
	d.Raw("🟢 включён и есть связь, 🟡 включён без связи, ⚪️ выключен")
	var tab [][]string
	for _, f := range l {
		icon := "⚪️"
		switch {
		case f.Up && f.Link:
			icon = "🟢"
		case f.Up:
			icon = "🟡"
		}
		tab = append(tab, []string{icon, f.ID, firstNonEmpty(f.Addr, f.Field("ssid"), f.Field("description"))})
	}
	d.Table([]int{2, 24, 15}, tab)
	d.Raw("Нажмите на интерфейс ниже, чтобы увидеть подробности.")
	return d.String()
}

// IfaceCard — подробности одного интерфейса.
func IfaceCard(raw []byte, id string) string {
	for _, f := range ParseIfaces(raw) {
		if f.ID != id {
			continue
		}
		var d Doc
		d.Title("🔌 " + f.Title)
		if f.Title != f.ID {
			d.KV("Идентификатор", f.ID)
		}
		d.KV("Тип", f.Type)
		d.KV("Состояние", map[bool]string{true: "включён", false: "выключен"}[f.Up])
		if _, known := yes(get(f.row, "link")); known {
			d.KV("Связь", map[bool]string{true: "есть", false: "нет"}[f.Link])
		}
		d.KV("Адрес", f.Addr)
		d.KV("Маска", str(get(f.row, "mask")))
		d.KV("MAC", str(get(f.row, "mac")))
		d.KV("MTU", str(get(f.row, "mtu")))
		d.KV("Шлюз/сервер", str(get(f.row, "remote")))
		d.KV("Уровень безопасности", str(get(f.row, "security-level")))
		if n, ok := num(get(f.row, "uptime")); ok && n > 0 {
			d.KV("Работает", Uptime(n))
		}
		if n := str(get(f.row, "interface-name")); n != "" && n != f.ID {
			d.KV("Имя в CLI", n) // KeenOS: псевдоним вроде AccessPoint / AccessPoint_5G
		}
		d.KV("SSID", str(get(f.row, "ssid")))
		return d.String()
	}
	return "Интерфейс не найден: " + Esc(id)
}

// Wan — результат разбора show/wans.
type Wan struct {
	ID, IP, Mode, Enc string
	UT, WB, WR        string
	utSec             float64
	hasUT             bool
}

func ParseWans(raw []byte) []Wan {
	v := Parse(raw)
	var out []Wan
	collect := func(m obj) {
		w := Wan{ID: str(get(m, "id")), IP: str(get(m, "ip")), Mode: str(get(m, "wm")), Enc: str(get(m, "we")), WB: str(get(m, "wb")), WR: str(get(m, "wr"))}
		if f, ok := num(get(m, "ut")); ok {
			w.utSec, w.hasUT = f, true
		}
		if w.ID != "" || w.IP != "" {
			out = append(out, w)
		}
	}
	if m := asObj(v); m != nil {
		if x := asObj(get(m, "wan")); x != nil {
			collect(x)
		}
		if x, ok := get(m, "wan").([]any); ok {
			for _, e := range x {
				if o := asObj(e); o != nil {
					collect(o)
				}
			}
		}
		if len(out) == 0 {
			collect(m)
		}
	}
	if len(out) == 0 {
		for _, m := range rows(v, "wan", "wans") {
			collect(m)
		}
	}
	return out
}

func Wans(raw []byte) string {
	ws := ParseWans(raw)
	if len(ws) == 0 {
		if v := Parse(raw); v != nil {
			return Generic(v, 20)
		}
		return ""
	}
	var d Doc
	for i, w := range ws {
		if i > 0 {
			d.Blank()
		}
		d.Title("🌍 Подключение к интернету: " + firstNonEmpty(w.ID, "?"))
		d.KV("Адрес", w.IP)
		if w.hasUT {
			d.KV("Подключено", HM(w.utSec)+" (ч:мм)")
		}
		// wm/we/wb/wr — Wi-Fi-подключение к вышестоящему роутеру. Сверено на железе с show/interface
		// (WifiStation0: bw "80", rate 1201): wb — ширина канала, МГц; wr — скорость соединения, Мбит/с.
		if w.Mode != "" || w.Enc != "" || w.WB != "" || w.WR != "" {
			d.KV("Wi-Fi: стандарт", w.Mode)
			d.KV("Wi-Fi: защита", strings.ToUpper(w.Enc))
			if w.WB != "" {
				d.KV("Wi-Fi: ширина канала", w.WB+" МГц")
			}
			if w.WR != "" {
				d.KV("Wi-Fi: скорость", w.WR+" Мбит/с")
			}
		}
	}
	return d.String()
}

// InternetStatus — show/internet/status.
type InternetStatus struct {
	Internet, Gateway, DNS, Captive    bool
	HasInternet, HasGW, HasDNS, HasCap bool
	GWAddr, GWIface, Checked           string
	Enabled, Reliable                  string
}

func ParseInternet(raw []byte) InternetStatus {
	v := Parse(raw)
	var s InternetStatus
	if v == nil {
		return s
	}
	s.Internet, s.HasInternet = yes(deep(v, "internet"))
	s.Gateway, s.HasGW = yes(deep(v, "gateway-accessible", "gatewayaccessible"))
	s.DNS, s.HasDNS = yes(deep(v, "dns-accessible", "dnsaccessible"))
	s.Captive, s.HasCap = yes(deep(v, "captive-accessible", "captiveaccessible"))
	if g := asObj(deep(v, "gateway")); g != nil {
		s.GWAddr = str(get(g, "address"))
		s.GWIface = str(get(g, "interface"))
		if !s.HasGW {
			s.Gateway, s.HasGW = yes(get(g, "accessible"))
		}
	}
	s.Checked = str(deep(v, "checked"))
	return s
}

func Internet(raw []byte) string {
	s := ParseInternet(raw)
	if !s.HasInternet && !s.HasGW && !s.HasDNS {
		if v := Parse(raw); v != nil {
			return Generic(v, 20)
		}
		return ""
	}
	var d Doc
	if s.HasInternet {
		d.Title(ok(s.Internet) + " Интернет " + map[bool]string{true: "работает", false: "недоступен"}[s.Internet])
	} else {
		d.Title("Интернет")
	}
	line := func(has bool, v bool, name string) {
		if has {
			d.Raw(ok(v) + " " + Esc(name))
		}
	}
	line(s.HasGW, s.Gateway, "Шлюз провайдера отвечает")
	line(s.HasDNS, s.DNS, "DNS отвечает")
	line(s.HasCap, s.Captive, "Проверочный сайт открывается")
	d.KV("Шлюз", s.GWAddr)
	d.KV("Через интерфейс", s.GWIface)
	if n, ok := num(s.Checked); ok && n > 0 {
		d.KV("Проверено", fmt.Sprintf("%.0f с назад", n))
	}
	return d.String()
}

// Route — строка таблицы маршрутов.
type Route struct{ Dst, GW, IF, Metric string }

func ParseRoutes(raw []byte) []Route {
	var out []Route
	for _, m := range rows(Parse(raw), "route", "routes") {
		dst := str(get(m, "destination", "dst", "network", "_key"))
		if mask := str(get(m, "mask")); mask != "" && !strings.Contains(dst, "/") && mask != "0.0.0.0" {
			dst += "/" + mask
		}
		if dst == "" {
			continue
		}
		if dst == "0.0.0.0" || dst == "0.0.0.0/0" || dst == "default" {
			dst = "по умолчанию"
		}
		out = append(out, Route{Dst: dst, GW: str(get(m, "gateway", "gw")), IF: str(get(m, "interface", "iface")), Metric: str(get(m, "metric"))})
	}
	return out
}

func Routes(raw []byte) string {
	rs := ParseRoutes(raw)
	if len(rs) == 0 {
		if v := Parse(raw); v != nil {
			return Generic(v, 20)
		}
		return ""
	}
	var d Doc
	d.Title(fmt.Sprintf("Маршруты: %d", len(rs)))
	for _, r := range rs {
		line := "<code>" + Esc(r.Dst) + "</code>"
		if r.GW != "" && r.GW != "0.0.0.0" {
			line += " → <code>" + Esc(r.GW) + "</code>"
		}
		if r.IF != "" {
			line += " через " + Esc(r.IF)
		}
		if r.Metric != "" {
			line += " (метрика " + Esc(r.Metric) + ")"
		}
		d.Raw(line)
	}
	return d.String()
}

// ---------- Клиенты ----------

// Client — устройство из show/ip/hotspot.
type Client struct {
	Name, IP, MAC, Via, Access string
	Online, Wifi, Known        bool
	RSSI, SSID, Rate, Port     string
	Uptime                     float64
	IPs                        []string // все IPv4 устройства (KeenOS даёт по записи на каждый IP)
	dhcp                       bool

	// Расширенные поля (v0.1.20, «Списки клиентов»): все читаются терпимо, пустые — «не известно».
	Hostname         string  // имя, которое устройство сообщило само (DHCP)
	Private          bool    // приватный (случайный) MAC: второй бит первого октета
	Policy           string  // id политики доступа ("" — по умолчанию)
	Schedule         string  // расписание ("" — всегда)
	Priority         int     // 1..7, 0 — не задан (6 по умолчанию)
	LimitRx, LimitTx float64 // ограничение скорости, кбит/с (0 — нет)
	RxBytes, TxBytes float64 // счётчики hotspot: rxbytes — принято клиентом, txbytes — отправлено им (см. docs/BOT.md)
	SegID, Segment   string  // Bridge0, «Home network»
	AP, Band, Mode   string  // WifiMaster1/AccessPoint0, «5 ГГц», «802.11ax»
	Security         string
	IPv6             int
	Duplex           string
}

// clientName: KeenOS при регистрации даёт имя «hostname - Home network - 2026-12-02 10:10»;
// такое автоимя сокращаем до hostname, заданное пользователем имя оставляем.
func clientName(name, host string) string {
	if host != "" && (name == "" || strings.HasPrefix(name, host+" - ")) {
		return host
	}
	if name == "" {
		return host
	}
	if i := strings.Index(name, " - "); i > 0 && autoNameRe.MatchString(name) {
		return name[:i]
	}
	return name
}

var autoNameRe = regexp.MustCompile(` - .+ - \d{4}-\d{2}-\d{2} \d{2}:\d{2}$`)

// dedupClients склеивает записи одного MAC (на железе: одно устройство с двумя IP — 192.168.10.77
// по DHCP и 172.16.x.x — давало две строки). Основной IP — из записи с DHCP-арендой.
func dedupClients(in []Client) []Client {
	idx := map[string]int{}
	var out []Client
	for _, c := range in {
		if c.MAC == "" {
			out = append(out, c)
			continue
		}
		i, seen := idx[c.MAC]
		if !seen {
			if c.IP != "" {
				c.IPs = []string{c.IP}
			}
			idx[c.MAC] = len(out)
			out = append(out, c)
			continue
		}
		o := &out[i]
		if c.IP != "" {
			o.IPs = append(o.IPs, c.IP)
		}
		if c.dhcp && !o.dhcp {
			o.IP, o.dhcp = c.IP, true
			o.IPs = append([]string{c.IP}, slices.DeleteFunc(o.IPs, func(s string) bool { return s == c.IP })...)
		}
		if o.Name == "" || o.Name == o.IP {
			o.Name = c.Name
		}
		o.Online = o.Online || c.Online
		o.RxBytes, o.TxBytes = max(o.RxBytes, c.RxBytes), max(o.TxBytes, c.TxBytes)
		o.IPv6 = max(o.IPv6, c.IPv6)
		o.Hostname = firstNonEmpty(o.Hostname, c.Hostname)
		o.Policy = firstNonEmpty(o.Policy, c.Policy)
		o.Schedule = firstNonEmpty(o.Schedule, c.Schedule)
		if o.Priority == 0 {
			o.Priority = c.Priority
		}
		o.LimitRx, o.LimitTx = max(o.LimitRx, c.LimitRx), max(o.LimitTx, c.LimitTx)
		o.AP, o.Mode, o.Security = firstNonEmpty(o.AP, c.AP), firstNonEmpty(o.Mode, c.Mode), firstNonEmpty(o.Security, c.Security)
		o.Known = o.Known || c.Known
		if o.Access != "deny" {
			o.Access = firstNonEmpty(c.Access, o.Access)
		}
		if c.Uptime < o.Uptime && c.Uptime > 0 {
			o.Uptime = c.Uptime
		}
	}
	return out
}

func (c Client) Title() string { return firstNonEmpty(c.Name, c.IP, c.MAC) }

func ParseClients(raw []byte) []Client {
	var out []Client
	for _, m := range rows(Parse(raw), "host", "hosts") {
		c := Client{
			Name: clientName(str(get(m, "name")), str(get(m, "hostname"))),
			IP:   str(get(m, "ip")), MAC: strings.ToLower(firstNonEmpty(str(get(m, "mac")), str(get(m, "_key")))),
			Access: str(get(m, "access")), SSID: str(get(m, "ssid")), RSSI: str(get(m, "rssi")),
		}
		if c.MAC == "" && c.IP == "" {
			continue
		}
		if c.IP == "0.0.0.0" {
			c.IP = ""
		}
		c.Via = str(get(m, "interface", "via"))
		c.Hostname = str(get(m, "hostname"))
		c.Private = PrivateMAC(c.MAC)
		c.Policy, c.Schedule = str(get(m, "policy")), str(get(m, "schedule"))
		if f, ok := num(get(m, "priority")); ok {
			c.Priority = int(f)
		}
		if ts := asObj(get(m, "traffic-shape")); ts != nil {
			c.LimitRx, _ = num(get(ts, "rx"))
			c.LimitTx, _ = num(get(ts, "tx"))
		}
		c.RxBytes, _ = num(get(m, "rxbytes"))
		c.TxBytes, _ = num(get(m, "txbytes"))
		if io := asObj(get(m, "interface")); io != nil {
			c.SegID = str(get(io, "id"))
			c.Segment = firstNonEmpty(str(get(io, "description")), str(get(io, "name")), c.SegID)
		}
		c.AP, c.Mode, c.Security = str(get(m, "ap")), str(get(m, "mode")), str(get(m, "security"))
		if l, ok := get(m, "ip6").([]any); ok {
			c.IPv6 = len(l)
		}
		act, known := yes(get(m, "active"))
		if !known {
			act, _ = yes(get(m, "link"))
		}
		c.Online = act
		c.Known, _ = yes(get(m, "registered"))
		c.Wifi = c.SSID != "" || c.RSSI != "" || strings.Contains(strings.ToLower(c.Via), "wifi") || get(m, "ap") != nil
		if f, ok := num(get(m, "uptime")); ok {
			c.Uptime = f
		}
		if f, ok := num(get(m, "txrate", "speed")); ok {
			c.Rate = fmt.Sprintf("%.0f Мбит/с", f)
		}
		if !c.Wifi {
			c.Port = str(get(m, "port"))
		}
		_, c.dhcp = get(m, "dhcp").(obj)
		out = append(out, c)
	}
	out = dedupClients(out)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		return strings.ToLower(out[i].Title()) < strings.ToLower(out[j].Title())
	})
	return out
}

// Online — число устройств онлайн.
func Online(cl []Client) int {
	n := 0
	for _, c := range cl {
		if c.Online {
			n++
		}
	}
	return n
}

func ClientIcon(c Client) string {
	switch {
	case c.Access == "deny":
		return "⛔️"
	case !c.Online:
		return "⚪️"
	case c.Wifi:
		return "📶"
	}
	return "🔌"
}

func Clients(raw []byte) string {
	cl := ParseClients(raw)
	if len(cl) == 0 {
		return ""
	}
	var d Doc
	d.Title(fmt.Sprintf("Устройства: %d онлайн из %d", Online(cl), len(cl)))
	for _, c := range cl {
		d.Raw(ClientIcon(c) + " <b>" + Esc(c.Title()) + "</b>  <code>" + Esc(c.IP) + "</code>")
	}
	return d.String()
}

// ---------- Прочие списки ----------

// generic list: заголовок + по строке на запись; поля — первые подходящие.
func listOf(title string, raw []byte, prefer []string, cols [][]string) string {
	v := Parse(raw)
	if v == nil {
		return ""
	}
	rs := rows(v, prefer...)
	if len(rs) == 0 {
		if asObj(v) != nil || v != nil {
			return "<b>" + Esc(title) + "</b>\nЗаписей нет."
		}
		return ""
	}
	var d Doc
	d.Title(fmt.Sprintf("%s: %d", title, len(rs)))
	for _, m := range rs {
		var parts []string
		for _, keys := range cols {
			if s := str(get(m, keys...)); s != "" && s != "0.0.0.0" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 { // ничего знакомого: первые скалярные поля
			names := make([]string, 0, len(m))
			for k := range m {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				if s := str(m[k]); s != "" && k != "_key" && len(parts) < 4 {
					parts = append(parts, k+"="+s)
				}
			}
		}
		d.Raw("• " + Esc(textx.TruncRunes(strings.Join(parts, " · "), 90)))
	}
	return d.String()
}

func DHCP(raw []byte) string {
	return listOf("Аренды DHCP", raw, []string{"lease", "binding", "bindings", "host"},
		[][]string{{"hostname", "name"}, {"ip"}, {"mac"}})
}
func WifiClients(raw []byte) string {
	return listOf("Wi-Fi устройства", raw, []string{"station", "stations", "associations"},
		[][]string{{"name", "hostname"}, {"ip"}, {"mac"}, {"ap", "interface"}, {"rssi"}})
}

// NAT: на KeenOS 5.1 show/ip/nat — это таблица трансляций (активные соединения), а не правила:
// [{"protocol":"TCP","src":..,"dst":..,"sport":..,"dport":..,"bytes":..}, ...].
func NAT(raw []byte) string {
	rs := rows(Parse(raw), "rule", "rules", "nat")
	if len(rs) == 0 || get(rs[0], "src") == nil {
		return listOf("Правила NAT", raw, []string{"rule", "rules", "nat"},
			[][]string{{"protocol", "proto"}, {"interface", "in"}, {"index"}, {"description"}})
	}
	byProto := map[string]int{}
	bySrc := map[string]int{}
	for _, m := range rs {
		byProto[strings.ToUpper(str(get(m, "protocol")))]++
		bySrc[str(get(m, "src"))]++
	}
	var d Doc
	d.Title(fmt.Sprintf("Соединения через NAT: %d", len(rs)))
	var ps []string
	for p, n := range byProto {
		ps = append(ps, fmt.Sprintf("%s %d", firstNonEmpty(p, "?"), n))
	}
	sort.Strings(ps)
	d.KV("По протоколам", strings.Join(ps, ", "))
	type kv struct {
		k string
		n int
	}
	var top []kv
	for k, n := range bySrc {
		top = append(top, kv{k, n})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].n > top[j].n || top[i].n == top[j].n && top[i].k < top[j].k })
	if len(top) > 5 {
		top = top[:5]
	}
	for _, t := range top {
		d.Raw("• " + code(t.k) + fmt.Sprintf(" — %d", t.n))
	}
	d.Blank()
	tab := [][]string{{"Прот", "Откуда", "Куда"}}
	for i, m := range rs {
		if i == 25 {
			break
		}
		tab = append(tab, []string{str(get(m, "protocol")), str(get(m, "src")) + ":" + str(get(m, "sport")), str(get(m, "dst")) + ":" + str(get(m, "dport"))})
	}
	d.Table([]int{4, 21, 21}, tab)
	if len(rs) > 25 {
		d.Raw(fmt.Sprintf("…и ещё %d", len(rs)-25))
	}
	return d.String()
}
func UPnP(raw []byte) string {
	return listOf("UPnP-пробросы", raw, []string{"redirect", "redirects", "mapping"},
		[][]string{{"protocol", "proto"}, {"interface"}, {"port"}, {"destination", "to"}, {"description"}})
}
func USB(raw []byte) string {
	return listOf("USB-устройства", raw, []string{"device", "devices", "usb"},
		[][]string{{"product", "model", "name"}, {"manufacturer", "vendor"}, {"serial"}, {"speed"}})
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// cloneMarks — признаки неоригинального железа в модели/названии прошивки (порты KeeneticOS на чужие роутеры).
var cloneMarks = []string{"cudy", "xiaomi", "redmi", "netis", "tp-link", "tplink", "mercusys", "asus", "tenda", "huawei",
	"mikrotik", "openwrt", "athens", "port", "mod", "d-link", "dlink", "totolink", "gl-inet", "glinet", "bpi", "h3c", "zte"}

// keeneticFamilies — названия моделей Keenetic (первое слово модели перед «(KN-xxxx)»).
var keeneticFamilies = map[string]bool{"start": true, "lite": true, "4g": true, "omni": true, "air": true, "extra": true,
	"city": true, "viva": true, "giga": true, "ultra": true, "peak": true, "hero": true, "speedster": true, "buddy": true,
	"skipper": true, "runner": true, "explorer": true, "challenger": true, "orbiter": true, "voyager": true, "titan": true,
	"sprinter": true, "hopper": true, "carrier": true, "giant": true, "roamer": true, "duo": true, "dsl": true, "launcher": true,
	"keenetic": true}

// foreignModel — первое слово модели похоже на модель чужого железа: не название Keenetic и с цифрами
// (WBR3000UAX, N6, AX1800, WR3000, BPI-R3). Новые модели Keenetic — словами (Hopper, Sprinter), поэтому слово без
// цифр, которого нет в списке, считаем оригиналом: меньше ложных срабатываний.
func foreignModel(model string) bool {
	name, _, _ := strings.Cut(model, "(")
	f := strings.Fields(strings.ToLower(name))
	if len(f) > 0 && f[0] == "keenetic" {
		f = f[1:]
	}
	if len(f) == 0 {
		return false
	}
	w := f[0]
	if keeneticFamilies[w] || strings.HasPrefix(w, "kn-") {
		return false
	}
	return strings.ContainsAny(w, "0123456789")
}

// OriginalKeenetic — роутер похож на оригинальный Keenetic (там KeenDNS работает и при сером IP). Проверка
// осторожная: производитель (manufacturer/vendor) должен содержать «Keenetic», модель — быть моделью Keenetic
// (порты пишут модель чужого железа: «WBR3000UAX (KN-3811)»), а модель, название прошивки и sandbox — не
// содержать признаков порта. Нет данных — не оригинальный. Ручная настройка router.original — выше всего.
func (r VersionInfo) OriginalKeenetic() bool {
	if !strings.Contains(strings.ToLower(r.Vendor), "keenetic") || foreignModel(r.Model) {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(r.Model+" "+r.Title+" "+r.Sandbox), func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-')
	})
	for _, w := range words {
		for _, m := range cloneMarks {
			if w == m || strings.HasPrefix(w, m) && len(m) > 3 && m != "port" {
				return false
			}
		}
	}
	return true
}
