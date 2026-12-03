package keenetic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// WAN — выбранный выход в интернет (не обязательно Ethernet: на этой сборке
// это может быть WifiMaster1/WifiStation0).
type WAN struct {
	ID        string // идентификатор NDMS, например WifiMaster1/WifiStation0
	Name      string // interface-name (ISP и т.п.)
	Linux     string // системное имя ядра (для iptables и SO_BINDTODEVICE)
	Address   string
	Type      string
	Link      string
	Connected bool
	Global    bool
	DefaultGW bool
	Priority  int
	Source    string // как выбрали (человеком читаемая цепочка источников)
}

func (w WAN) Addr() netip.Addr {
	a, _ := netip.ParseAddr(w.Address)
	return a
}

func (w WAN) String() string {
	if w.ID == "" {
		return "WAN не определён"
	}
	linux := w.Linux
	if linux == "" {
		linux = "(системное имя не получено)"
	}
	flags := []string{}
	if w.DefaultGW {
		flags = append(flags, "default-route")
	}
	if w.Global {
		flags = append(flags, "global")
	}
	if w.Connected {
		flags = append(flags, "connected")
	}
	return fmt.Sprintf("WAN %s (%s)\n  Linux: %s\n  адрес: %s\n  тип: %s  link: %s  %s\n  источник: %s",
		w.ID, w.Name, linux, w.Address, w.Type, w.Link, strings.Join(flags, ", "), w.Source)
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
	return s == "yes" || s == "true" || s == "up" || (s == "" && strings.ToLower(i.Link) == "up")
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

// isWANCandidate: критерии из реального show/interface (Keenetic-Router-Pro,
// «derived from real show/interface output»): role содержит inet, либо
// global=true и задан priority (список «Приоритеты подключений» в веб-интерфейсе).
// defaultgw — текущий маршрут по умолчанию (офиц. пример show interface ISP).
func (i ifaceJSON) isWANCandidate() bool {
	if i.DefaultGW.Bool() || i.hasInetRole() {
		return true
	}
	return i.Global.Bool() && i.Priority > 0
}

func toWAN(i ifaceJSON, key string) WAN {
	id := i.ID
	if id == "" {
		id = key
	}
	return WAN{
		ID: id, Name: i.InterfaceName, Linux: i.SystemName,
		Address: i.Address, Type: i.Type, Link: i.Link,
		Connected: i.isConnected(), Global: i.Global.Bool(),
		DefaultGW: i.DefaultGW.Bool(), Priority: i.Priority,
	}
}

// DetectWAN определяет текущий выход в интернет.
// Порядок источников (ни один не предполагает eth3):
//  1. Явный override (id) — если задан.
//  2. Поле интерфейса в show/internet/status, если оно есть
//     (документация сторонних клиентов; набор полей на 5.1.10 для status
//     в этом проекте ещё не снимался — отсутствие поля просто пропускаем).
//  3. show/wans: формат {wan:{id}} как в Ground-Zerro/keenetic-white-ip;
//     также допускаем список или карту — разбираем только то, что есть в JSON.
//  4. show/interface: интерфейс с defaultgw, иначе connected+global/priority,
//     включая WifiStation.
func (r *RCI) DetectWAN(ctx context.Context, overrideID string) (WAN, error) {
	ifaces, err := r.interfaceMap(ctx)
	if err != nil {
		return WAN{}, fmt.Errorf("show/interface: %w", err)
	}
	hintI, hintSrc := r.hintFromInternet(ctx)
	hintW, hintWSrc := r.hintFromWans(ctx)

	if overrideID != "" {
		w, err := pickByID(ifaces, overrideID)
		if err != nil {
			return WAN{}, err
		}
		w.Source = "задан явно: " + overrideID
		r.fillLinux(ctx, &w)
		return w, nil
	}

	var reasons []string
	tryHint := func(id, src string) (WAN, bool) {
		if id == "" {
			return WAN{}, false
		}
		w, err := pickByID(ifaces, id)
		if err != nil {
			reasons = append(reasons, src+"="+id+" (нет в show/interface)")
			return WAN{}, false
		}
		w.Source = src
		r.fillLinux(ctx, &w)
		return w, true
	}
	if w, ok := tryHint(hintI, hintSrc); ok {
		return w, nil
	}
	if w, ok := tryHint(hintW, hintWSrc); ok {
		return w, nil
	}

	var cands []WAN
	for k, i := range ifaces {
		if i.isWANCandidate() {
			cands = append(cands, toWAN(i, k))
		}
	}
	if w, ok := pickBest(cands); ok {
		w.Source = "show/interface: " + strings.Join(append(reasons, "defaultgw/global+priority"), "; ")
		r.fillLinux(ctx, &w)
		return w, nil
	}
	return WAN{}, fmt.Errorf("не удалось определить WAN (show/interface без defaultgw/global; %s)", strings.Join(reasons, "; "))
}

func pickBest(cands []WAN) (WAN, bool) {
	score := func(w WAN) int {
		s := 0
		if w.DefaultGW {
			s += 100
		}
		if w.Connected {
			s += 20
		}
		if strings.ToLower(w.Link) == "up" {
			s += 10
		}
		if w.Global {
			s += 5
		}
		s += w.Priority // типичные значения сотен, как 700 в справке Keenetic
		return s
	}
	var best WAN
	bestS := -1
	for _, w := range cands {
		if s := score(w); s > bestS {
			best, bestS = w, s
		}
	}
	return best, bestS >= 0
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
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (r *RCI) hintFromInternet(ctx context.Context) (id, src string) {
	code, b, err := r.Do(ctx, "GET", "show/internet/status", nil)
	if err != nil || code != 200 {
		return "", ""
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return "", ""
	}
	// Имена полей не выдумываем: берём только если ключ реально есть.
	for _, k := range []string{"interface", "interface-name", "id", "wan"} {
		if s := jsonString(m[k]); s != "" {
			return s, "show/internet/status." + k
		}
	}
	return "", ""
}

func (r *RCI) hintFromWans(ctx context.Context) (id, src string) {
	code, b, err := r.Do(ctx, "GET", "show/wans", nil)
	if err != nil || code != 200 {
		return "", ""
	}
	var raw any
	if json.Unmarshal(b, &raw) != nil {
		return "", ""
	}
	if s := firstWanID(raw); s != "" {
		return s, "show/wans"
	}
	return "", ""
}

// firstWanID понимает формат keenetic-white-ip {wan:{id}} и более общие
// карты/списки, если в них есть поле id. Если в карте несколько интерфейсов,
// предпочитаем тот, у кого defaultgw=yes.
func firstWanID(v any) string {
	switch t := v.(type) {
	case map[string]any:
		if s := jsonString(t["id"]); s != "" {
			return s
		}
		if w, ok := t["wan"]; ok {
			if s := firstWanID(w); s != "" {
				return s
			}
		}
		var fallback string
		for _, c := range t {
			if m, ok := c.(map[string]any); ok {
				id := jsonString(m["id"])
				if id == "" {
					continue
				}
				if jsonYes(m["defaultgw"]) {
					return id
				}
				if fallback == "" {
					fallback = id
				}
			}
		}
		if fallback != "" {
			return fallback
		}
	case []any:
		for _, c := range t {
			if s := firstWanID(c); s != "" {
				return s
			}
		}
	}
	return ""
}

func (r *RCI) fillLinux(ctx context.Context, w *WAN) {
	if w.Linux != "" {
		return
	}
	if s, err := r.SystemNameOf(ctx, w.ID); err == nil && s != "" {
		w.Linux = s
	}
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
		// ответ может быть объектом интерфейса
		var i ifaceJSON
		if json.Unmarshal(b, &i) == nil && i.SystemName != "" {
			return i.SystemName, nil
		}
		var wrap map[string]ifaceJSON
		if json.Unmarshal(b, &wrap) == nil {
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
		// ndmc часто печатает "system-name: apclix0"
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
	var s string
	if json.Unmarshal(b, &s) == nil {
		s = strings.TrimSpace(s)
		if s != "" && !strings.Contains(s, " ") {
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
