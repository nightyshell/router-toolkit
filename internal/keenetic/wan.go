package keenetic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// WAN — выбранный выход в интернет (Ethernet, Vlan, WifiStation, PPPoE…).
type WAN struct {
	ID        string // идентификатор NDMS, например WifiMaster1/WifiStation0
	Name      string // interface-name (ISP и т.п.) — это не Linux-имя
	Linux     string // системное имя ядра (iptables, SO_BINDTODEVICE); пусто = неизвестно
	Address   string
	Type      string
	Link      string
	Connected bool
	Global    bool
	DefaultGW bool
	Priority  int
	Source    string
}

func (w WAN) Addr() netip.Addr {
	a, _ := netip.ParseAddr(w.Address)
	return a
}

func (w WAN) Live() bool {
	if strings.ToLower(w.Link) != "up" || !w.Connected {
		return false
	}
	a := w.Addr()
	return a.IsValid() && a.Is4()
}

func (w WAN) linuxLabel() string {
	if w.Linux == "" {
		return "?"
	}
	return w.Linux
}

func (w WAN) String() string {
	if w.ID == "" {
		return "WAN не определён"
	}
	flags := []string{}
	if w.DefaultGW {
		flags = append(flags, "defaultgw")
	}
	if w.Global {
		flags = append(flags, "global")
	}
	if w.Connected {
		flags = append(flags, "connected")
	}
	return fmt.Sprintf("WAN %s (%s)\n  Linux: %s\n  адрес: %s\n  тип: %s  link: %s  %s\n  источник: %s",
		w.ID, w.Name, w.linuxLabel(), w.Address, w.Type, w.Link, strings.Join(flags, ", "), w.Source)
}

// Candidate — участник выбора WAN (для --debug).
type Candidate struct {
	WAN
	Score      int
	DefaultRte bool
	Note       string
}

// WANDiag — полный отчёт выбора.
type WANDiag struct {
	Chosen     WAN
	Hints      []string
	RouteIF    string
	Candidates []Candidate
}

func (d WANDiag) DebugString() string {
	var b strings.Builder
	b.WriteString("Источники:\n")
	if len(d.Hints) == 0 {
		b.WriteString("  (подсказок нет)\n")
	}
	for _, h := range d.Hints {
		fmt.Fprintf(&b, "  %s\n", h)
	}
	if d.RouteIF != "" {
		fmt.Fprintf(&b, "  show/ip/route 0.0.0.0/0 interface = %s\n", d.RouteIF)
	} else {
		b.WriteString("  show/ip/route: маршрут по умолчанию не найден\n")
	}
	b.WriteString("Кандидаты (очки, больше — лучше):\n")
	// уже отсортированы в ExplainWAN
	for _, c := range d.Candidates {
		mark := "✖"
		if c.Live() {
			mark = "✔"
		}
		fmt.Fprintf(&b, "  %5d %s %-32s link=%s connected=%v addr=%s defaultgw=%v default-route=%v global=%v prio=%d  %s\n",
			c.Score, mark, c.ID, c.Link, c.Connected, dash(c.Address), c.DefaultGW, c.DefaultRte, c.Global, c.Priority, c.Note)
	}
	if d.Chosen.ID != "" {
		fmt.Fprintf(&b, "\nВыбран:\n%s\n", d.Chosen)
	}
	return strings.TrimRight(b.String(), "\n")
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

type ifaceJSON struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	Descr         string `json:"description"`
	InterfaceName string `json:"interface-name"`
	Address       string `json:"address"`
	State         string `json:"state"`
	Link          string `json:"link"`
	Connected     string `json:"connected"`
	SystemName    string `json:"system-name"`
	Global        YesNo  `json:"global"`
	DefaultGW     YesNo  `json:"defaultgw"`
	Priority      int    `json:"priority"`
	Role          any    `json:"role"`
}

func (i ifaceJSON) isConnected() bool {
	s := strings.ToLower(i.Connected)
	return s == "yes" || s == "true" || s == "up"
}

func (i ifaceJSON) isWANCandidate() bool {
	if i.DefaultGW.Bool() || i.hasInetRole() {
		return true
	}
	return i.Global.Bool() && i.Priority > 0
}

func (i ifaceJSON) hasInetRole() bool {
	check := func(s string) bool {
		s = strings.ToLower(s)
		return s == "inet" || s == "internet" || s == "wan"
	}
	switch t := i.Role.(type) {
	case string:
		return check(t)
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func toWAN(i ifaceJSON, key string) WAN {
	id := i.ID
	if id == "" {
		id = key
	}
	linux := strings.TrimSpace(i.SystemName)
	// interface-name (ISP, Station5G) — псевдоним NDMS, не Linux-имя.
	// Берём его только если такое устройство реально есть в ядре.
	if linux == "" {
		if n := strings.TrimSpace(i.InterfaceName); n != "" && linuxIfaceExists(n) {
			linux = n
		}
	}
	return WAN{
		ID: id, Name: i.InterfaceName, Linux: linux,
		Address: i.Address, Type: i.Type, Link: i.Link,
		Connected: i.isConnected(), Global: i.Global.Bool(),
		DefaultGW: i.DefaultGW.Bool(), Priority: i.Priority,
	}
}

func linuxIfaceExists(name string) bool {
	if name == "" || strings.Contains(name, "/") {
		return false
	}
	_, err := os.Stat("/sys/class/net/" + name)
	return err == nil
}

// ScoreWAN: живой (link up + connected + IPv4) всегда выше любого down/без адреса.
// Дальше — совпадение с default route, defaultgw, global, priority.
func ScoreWAN(w WAN, defaultRouteID string) (int, string) {
	var notes []string
	if w.Live() {
		s := 10000
		notes = append(notes, "живой")
		if isSameIF(w, defaultRouteID) {
			s += 200
			notes = append(notes, "в default route")
		}
		if w.DefaultGW {
			s += 50
			notes = append(notes, "defaultgw")
		}
		if w.Global {
			s += 5
		}
		s += w.Priority
		return s, strings.Join(notes, ", ")
	}
	s := -10000
	notes = append(notes, "не живой")
	if strings.ToLower(w.Link) != "up" {
		notes = append(notes, "link≠up")
	}
	if !w.Connected {
		notes = append(notes, "не connected")
	}
	if !w.Addr().Is4() {
		notes = append(notes, "нет IPv4")
	}
	if w.DefaultGW {
		s += 50
		notes = append(notes, "defaultgw (устаревший?)")
	}
	s += w.Priority
	return s, strings.Join(notes, ", ")
}

func isSameIF(w WAN, id string) bool {
	if id == "" {
		return false
	}
	return w.ID == id || w.Name == id
}

// DetectWAN определяет текущий выход в интернет.
// Порядок источников (eth3 никогда не подставляется):
//  1. Явный override (id).
//  2. show/internet/status → gateway.interface (проверено на KeenOS 5.1.10).
//  3. show/wans → wan.id (ответ может быть JSON-строкой; wan.ip — адрес).
//  4. show/ip/route → interface у 0.0.0.0/0.
//  5. Ранжирование show/interface: живой с адресом бьёт down/без адреса,
//     затем default route / defaultgw / global+priority.
func (r *RCI) DetectWAN(ctx context.Context, overrideID string) (WAN, error) {
	d, err := r.ExplainWAN(ctx, overrideID)
	return d.Chosen, err
}

func (r *RCI) ExplainWAN(ctx context.Context, overrideID string) (WANDiag, error) {
	var d WANDiag
	ifaces, err := r.interfaceMap(ctx)
	if err != nil {
		return d, fmt.Errorf("show/interface: %w", err)
	}

	hintI, hintISrc := r.hintFromInternet(ctx)
	if hintI != "" {
		d.Hints = append(d.Hints, hintISrc+" = "+hintI)
	}
	hintW, hintWIP, hintWSrc := r.hintFromWans(ctx)
	if hintW != "" {
		h := hintWSrc + " = " + hintW
		if hintWIP != "" {
			h += "  wan.ip=" + hintWIP
		}
		d.Hints = append(d.Hints, h)
	}
	d.RouteIF = r.hintFromRoute(ctx)
	addrOf := func(id string) string {
		if hintWIP != "" && (id == hintW || id == "") {
			return hintWIP
		}
		return ""
	}
	enrich := func(w *WAN) {
		if w.Address == "" && hintWIP != "" && (w.ID == hintW || w.Name == hintW) {
			w.Address = hintWIP
		}
		r.fillLinux(ctx, w)
	}

	if overrideID != "" {
		w, err := pickByID(ifaces, overrideID)
		if err != nil {
			return d, err
		}
		w.Source = "задан явно: " + overrideID
		enrich(&w)
		d.Chosen = w
		d.Candidates = r.rankAll(ifaces, d.RouteIF, addrOf)
		return d, nil
	}

	tryHint := func(id, src string) bool {
		if id == "" {
			return false
		}
		w, err := pickByID(ifaces, id)
		if err != nil {
			d.Hints = append(d.Hints, src+"="+id+" (нет в show/interface)")
			return false
		}
		enrich(&w)
		if !w.Live() {
			d.Hints = append(d.Hints, src+"="+id+" (отклонён: не живой, link="+w.Link+" addr="+dash(w.Address)+")")
			return false
		}
		w.Source = src
		d.Chosen = w
		return true
	}
	// Порядок: internet/status → show/wans → default route → ранжирование.
	_ = tryHint(hintI, strings.TrimSuffix(hintISrc, " = "+hintI))
	if d.Chosen.ID == "" {
		_ = tryHint(hintW, "show/wans wan.id")
	}
	if d.Chosen.ID == "" {
		_ = tryHint(d.RouteIF, "show/ip/route 0.0.0.0/0")
	}
	d.Candidates = r.rankAll(ifaces, d.RouteIF, addrOf)
	if d.Chosen.ID != "" {
		return d, nil
	}
	if len(d.Candidates) > 0 && d.Candidates[0].Live() {
		w := d.Candidates[0].WAN
		w.Source = "ранжирование show/interface"
		enrich(&w)
		d.Chosen = w
		return d, nil
	}
	return d, fmt.Errorf("не удалось определить живой WAN (есть адрес, link up, connected); см. rtk router wan --debug")
}

func (r *RCI) rankAll(ifaces map[string]ifaceJSON, routeIF string, extraAddr func(string) string) []Candidate {
	var out []Candidate
	for k, i := range ifaces {
		w := toWAN(i, k)
		if w.Address == "" {
			if a := extraAddr(w.ID); a != "" {
				w.Address = a
			}
		}
		// Не тащим в кандидаты обычные LAN-мосты только потому, что они «живые».
		// Нужен WAN-признак (defaultgw/global+priority/role) или участие в default route.
		if !i.isWANCandidate() && !isSameIF(w, routeIF) {
			continue
		}
		sc, note := ScoreWAN(w, routeIF)
		out = append(out, Candidate{WAN: w, Score: sc, DefaultRte: isSameIF(w, routeIF), Note: note})
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Score > out[i].Score || (out[j].Score == out[i].Score && out[j].ID < out[i].ID) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func pickByID(ifaces map[string]ifaceJSON, id string) (WAN, error) {
	if i, ok := ifaces[id]; ok {
		return toWAN(i, id), nil
	}
	for k, i := range ifaces {
		if i.ID == id || i.InterfaceName == id {
			return toWAN(i, k), nil
		}
	}
	return WAN{}, fmt.Errorf("интерфейс %q не найден в show/interface", id)
}

func (r *RCI) interfaceMap(ctx context.Context) (map[string]ifaceJSON, error) {
	code, b, err := r.Do(ctx, "GET", "show/interface", nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("HTTP %d", code)
	}
	m := map[string]ifaceJSON{}
	if err := json.Unmarshal(unwrapJSON(b), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// unwrapJSON: некоторые RCI-ответы (на 5.1.10 — show/wans) приходят JSON-строкой,
// то есть json.Unmarshal один раз даёт string; его нужно разобрать ещё раз
// (тот же приём, что в Ground-Zerro/keenetic-white-ip).
func unwrapJSON(b []byte) []byte {
	cur := bytes.TrimSpace(b)
	for i := 0; i < 3; i++ {
		var s string
		if json.Unmarshal(cur, &s) != nil {
			return cur
		}
		s = strings.TrimSpace(s)
		if s == "" || (s[0] != '{' && s[0] != '[') {
			return cur
		}
		cur = []byte(s)
	}
	return cur
}

func (r *RCI) hintFromInternet(ctx context.Context) (id, src string) {
	code, b, err := r.Do(ctx, "GET", "show/internet/status", nil)
	if err != nil || code != 200 {
		return "", ""
	}
	return parseInternetStatusIF(b)
}

// parseInternetStatusIF: на KeenOS 5.1.10 (Cudy WBR3000UAX, 2026-12-03)
// интерфейс лежит в gateway.interface. Другие ключи — запасные, если поле есть.
func parseInternetStatusIF(b []byte) (id, src string) {
	var m map[string]any
	if json.Unmarshal(unwrapJSON(b), &m) != nil {
		return "", ""
	}
	if g, ok := m["gateway"].(map[string]any); ok {
		if s := jsonString(g["interface"]); s != "" {
			return s, "show/internet/status.gateway.interface"
		}
	}
	for _, k := range []string{"interface", "interface-name", "id", "wan"} {
		if s := jsonString(m[k]); s != "" {
			return s, "show/internet/status." + k
		}
	}
	return "", ""
}

func (r *RCI) hintFromWans(ctx context.Context) (id, ip, src string) {
	code, b, err := r.Do(ctx, "GET", "show/wans", nil)
	if err != nil || code != 200 {
		return "", "", ""
	}
	id, ip = parseWans(b)
	if id == "" {
		return "", "", ""
	}
	return id, ip, "show/wans wan.id"
}

// parseWans понимает {wan:{id,ip}} (в том числе после двойного Unmarshal)
// и более общие карты/списки.
func parseWans(b []byte) (id, ip string) {
	var raw any
	if json.Unmarshal(unwrapJSON(b), &raw) != nil {
		return "", ""
	}
	return extractWan(raw)
}

func extractWan(v any) (id, ip string) {
	switch t := v.(type) {
	case map[string]any:
		if w, ok := t["wan"]; ok {
			if id, ip = extractWan(w); id != "" {
				return id, ip
			}
		}
		id = jsonString(t["id"])
		ip = jsonString(t["ip"])
		if ip == "" {
			ip = jsonString(t["address"])
		}
		if id != "" {
			return id, ip
		}
		var fallbackID, fallbackIP string
		for _, c := range t {
			cid, cip := extractWan(c)
			if cid == "" {
				continue
			}
			if m, ok := c.(map[string]any); ok && jsonYes(m["defaultgw"]) {
				return cid, cip
			}
			if fallbackID == "" {
				fallbackID, fallbackIP = cid, cip
			}
		}
		return fallbackID, fallbackIP
	case []any:
		for _, c := range t {
			if id, ip = extractWan(c); id != "" {
				return id, ip
			}
		}
	}
	return "", ""
}

func (r *RCI) hintFromRoute(ctx context.Context) string {
	code, b, err := r.Do(ctx, "GET", "show/ip/route", nil)
	if err != nil || code != 200 {
		return ""
	}
	return parseDefaultRouteIF(b)
}

// parseDefaultRouteIF: interface у маршрута 0.0.0.0/0 (или 0.0.0.0 + mask 0.0.0.0).
// Формат с полями destination/interface подтверждён примером с форума Keenetic
// и типами keenetic-rci / gokeenapi; обёртка может быть массивом или {"route":[…]}.
func parseDefaultRouteIF(b []byte) string {
	var raw any
	if json.Unmarshal(unwrapJSON(b), &raw) != nil {
		return ""
	}
	var bestIF string
	bestMetric := int64(1 << 30)
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if r, ok := t["route"]; ok {
				walk(r)
			}
			dest := jsonString(t["destination"])
			mask := jsonString(t["mask"])
			iface := jsonString(t["interface"])
			if iface != "" && isDefaultDest(dest, mask) && !jsonYes(t["rejecting"]) {
				met := jsonInt(t["metric"])
				if bestIF == "" || met < bestMetric {
					bestIF, bestMetric = iface, met
				}
			}
			// не спускаемся во все ключи без нужды — route уже обработан,
			// одиночный объект маршрута тоже.
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(raw)
	return bestIF
}

func isDefaultDest(dest, mask string) bool {
	switch dest {
	case "0.0.0.0/0", "0.0.0.0", "default":
		return mask == "" || mask == "0.0.0.0" || mask == "0"
	}
	return false
}

func (r *RCI) fillLinux(ctx context.Context, w *WAN) {
	if w.Linux != "" && linuxIfaceExists(w.Linux) {
		return
	}
	if w.Linux != "" {
		// system-name уже есть в JSON, но /sys может быть недоступен в тестах —
		// доверяем непустому system-name, если оно не похоже на NDMS-id со слэшем.
		if !strings.Contains(w.Linux, "/") {
			return
		}
		w.Linux = ""
	}
	if s, err := r.SystemNameOf(ctx, w.ID); err == nil && s != "" {
		w.Linux = s
		return
	}
	if w.Address != "" {
		if n := linuxByIPv4(w.Address); n != "" {
			w.Linux = n
		}
	}
}

// linuxByIPv4 ищет системное имя по адресу в net.Interfaces (ip addr / ifconfig).
func linuxByIPv4(addr string) string {
	want, err := netip.ParseAddr(addr)
	if err != nil || !want.Is4() {
		return ""
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			var got netip.Addr
			switch t := a.(type) {
			case *net.IPNet:
				got, _ = netip.ParseAddr(t.IP.String())
			default:
				s := a.String()
				if p, err := netip.ParsePrefix(s); err == nil {
					got = p.Addr()
				} else {
					got, _ = netip.ParseAddr(s)
				}
			}
			if got == want {
				return i.Name
			}
		}
	}
	return ""
}

// SystemNameOf — Linux-имя интерфейса NDMS.
// GET show/interface/system-name?name=… (форум Keenetic); для имён со слэшем
// (WifiMaster1/WifiStation0) путь в URL ломается, поэтому пробуем query и
// POST {"show":{"interface":{"name":"…"}}} (приём из keenetic-mcp для таких имён).
func (r *RCI) SystemNameOf(ctx context.Context, id string) (string, error) {
	q := "show/interface/system-name?name=" + url.QueryEscape(id)
	if _, b, err := r.Do(ctx, "GET", q, nil); err == nil {
		if s := parseSystemName(b); s != "" {
			return s, nil
		}
	}
	body, _ := json.Marshal(map[string]any{"show": map[string]any{"interface": map[string]any{"name": id}}})
	if code, b, err := r.Do(ctx, "POST", "", body); err == nil && code == 200 {
		if s := parseSystemName(b); s != "" {
			return s, nil
		}
		var i ifaceJSON
		if json.Unmarshal(unwrapJSON(b), &i) == nil && i.SystemName != "" {
			return i.SystemName, nil
		}
		var wrap map[string]ifaceJSON
		if json.Unmarshal(unwrapJSON(b), &wrap) == nil {
			for _, x := range wrap {
				if x.SystemName != "" {
					return x.SystemName, nil
				}
			}
		}
	}
	if out, err := Ndmc(ctx, "show interface "+id+" system-name"); err == nil {
		if s := parseSystemName([]byte(out)); s != "" {
			return s, nil
		}
		for _, line := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(k) == "system-name" {
				return strings.TrimSpace(v), nil
			}
		}
	}
	return "", fmt.Errorf("system-name для %s не получен", id)
}

func parseSystemName(b []byte) string {
	b = unwrapJSON(b)
	var s string
	if json.Unmarshal(b, &s) == nil {
		s = strings.TrimSpace(s)
		if s != "" && !strings.Contains(s, " ") && !strings.Contains(s, "/") {
			return s
		}
	}
	var m struct {
		SystemName string `json:"system-name"`
	}
	if json.Unmarshal(b, &m) == nil {
		return strings.TrimSpace(m.SystemName)
	}
	return ""
}
