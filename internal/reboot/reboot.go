// Package reboot: перезагрузка роутера по расписанию средствами KeeneticOS.
//
// Рецепт (справка Keenetic «Rebooting a router on schedule»): расписание длиной 1 минута,
//
//	schedule rebootrouter / action start <мин> <час> <дни> / action stop <мин+1> <час> <дни> / exit
//	system reboot schedule rebootrouter / system configuration save
//
// Дни: * — каждый день; 1..6 — пн..сб; 0 или 7 — воскресенье; несколько — через запятую без пробелов.
// Выключение: no system reboot schedule; удаление: no system reboot schedule + no schedule rebootrouter.
//
// action — команда подрежима (config-sched). ndmc -c выполняет одну команду в своём сеансе, поэтому
// последовательность подаётся в интерактивный `ndmc` (без -c) через stdin — это НЕ проверено на роутере.
package reboot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const SchedName = "rebootrouter"

// Plan — желаемое расписание перезагрузки.
type Plan struct {
	Hour, Min int
	Days      string // нормализованное поле dow: "*", "1,2,3,4,5", "0,6", "2,4" …
}

var daysRe = regexp.MustCompile(`^(\*|[0-7](,[0-7])*)$`)

// ParseTime разбирает «03:30», «3:30», «3.30», «0330», «3 30».
func ParseTime(s string) (h, m int, err error) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.NewReplacer(".", ":", ",", ":", " ", ":", "-", ":").Replace(s)
	var a, b string
	if strings.Contains(s, ":") {
		a, b, _ = strings.Cut(s, ":")
	} else if len(s) == 4 || len(s) == 3 {
		a, b = s[:len(s)-2], s[len(s)-2:]
	} else {
		return 0, 0, errors.New("время пишут как ЧЧ:ММ, например 03:30")
	}
	h, e1 := strconv.Atoi(a)
	m, e2 := strconv.Atoi(b)
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, errors.New("время пишут как ЧЧ:ММ, часы 0–23, минуты 0–59")
	}
	return h, m, nil
}

var dayWords = map[string]int{
	"вс": 0, "вск": 0, "sun": 0, "пн": 1, "mon": 1, "вт": 2, "tue": 2, "ср": 3, "wed": 3,
	"чт": 4, "thu": 4, "пт": 5, "fri": 5, "сб": 6, "sat": 6,
}

// ParseDays разбирает дни: «каждый день», «будни», «выходные», «пн,ср,пт», «1,3,5», «mon wed».
func ParseDays(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "*", "каждый день", "ежедневно", "все", "каждый":
		return "*", nil
	case "будни", "будние", "пн-пт", "weekdays":
		return "1,2,3,4,5", nil
	case "выходные", "сб,вс", "weekends":
		return "0,6", nil
	}
	set := map[int]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '/' }) {
		if n, ok := dayWords[f]; ok {
			set[n] = true
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > 7 {
			return "", fmt.Errorf("не понял день «%s»: пишите пн,вт,ср,чт,пт,сб,вс или «будни», «выходные», «каждый день»", f)
		}
		if n == 7 {
			n = 0
		}
		set[n] = true
	}
	if len(set) == 0 {
		return "", errors.New("не указаны дни")
	}
	if len(set) == 7 {
		return "*", nil
	}
	var ns []int
	for n := range set {
		ns = append(ns, n)
	}
	sort.Ints(ns)
	var out []string
	for _, n := range ns {
		out = append(out, strconv.Itoa(n))
	}
	return strings.Join(out, ","), nil
}

// NormDays приводит dow из конфигурации к виду ParseDays (7 → 0, порядок, все 7 дней → *).
func NormDays(dow string) string {
	d, err := ParseDays(strings.ReplaceAll(dow, ",", " "))
	if err != nil {
		return dow
	}
	return d
}

var dayNames = map[int]string{0: "вс", 1: "пн", 2: "вт", 3: "ср", 4: "чт", 5: "пт", 6: "сб"}

// DaysText — дни по-русски.
func DaysText(dow string) string {
	switch dow {
	case "*":
		return "каждый день"
	case "1,2,3,4,5":
		return "по будням (пн–пт)"
	case "0,6":
		return "по выходным (сб, вс)"
	}
	var out []string
	for _, f := range strings.Split(dow, ",") {
		n, err := strconv.Atoi(f)
		if err != nil {
			return dow
		}
		if n == 7 {
			n = 0
		}
		out = append(out, dayNames[n])
	}
	return strings.Join(out, ", ")
}

func (p Plan) TimeText() string { return fmt.Sprintf("%02d:%02d", p.Hour, p.Min) }

func valid(p Plan) error {
	if p.Hour < 0 || p.Hour > 23 || p.Min < 0 || p.Min > 59 {
		return errors.New("недопустимое время")
	}
	if !daysRe.MatchString(p.Days) {
		return errors.New("недопустимые дни")
	}
	return nil
}

// SetCommands — команды для включения/изменения расписания. Если расписание rebootrouter уже есть,
// оно удаляется целиком (вместе с привязкой) и создаётся заново — так не остаются старые интервалы.
func SetCommands(p Plan, exists bool) ([]string, error) {
	if err := valid(p); err != nil {
		return nil, err
	}
	stopMin, stopHour := p.Min+1, p.Hour
	if stopMin == 60 {
		stopMin, stopHour = 0, (p.Hour+1)%24 // 23:59 → 00:00; переход через полночь для stop — не проверен
	}
	var c []string
	if exists {
		c = append(c, "no system reboot schedule", "no schedule "+SchedName)
	}
	c = append(c,
		"schedule "+SchedName,
		fmt.Sprintf("action start %d %d %s", p.Min, p.Hour, p.Days),
		fmt.Sprintf("action stop %d %d %s", stopMin, stopHour, p.Days),
		"exit",
		"system reboot schedule "+SchedName,
		"system configuration save",
	)
	return c, nil
}

// DisableCommands — выключить перезагрузку по расписанию, само расписание оставить (можно включить снова).
func DisableCommands() []string {
	return []string{"no system reboot schedule", "system configuration save"}
}

// EnableCommands — снова привязать сохранённое расписание rebootrouter.
func EnableCommands() []string {
	return []string{"system reboot schedule " + SchedName, "system configuration save"}
}

// DeleteCommands — выключить и удалить расписание.
func DeleteCommands() []string {
	return []string{"no system reboot schedule", "no schedule " + SchedName, "system configuration save"}
}

// State — что сейчас настроено.
type State struct {
	Exists   bool   // расписание rebootrouter создано
	Attached bool   // привязано: system reboot schedule rebootrouter
	AttachOK bool   // удалось ли определить привязку
	Plan     Plan   // время и дни (по действию start)
	Actions  int    // число действий start
	Other    string // если расписание сложное (несколько интервалов) — описание
}

type action struct {
	kind       string
	min, hour  int
	dow        string
	haveFields bool
}

// ParseConfig разбирает расписание rebootrouter из JSON (`GET /rci/schedule`) и текст running-config
// (для строки `system reboot schedule …`). Любой из источников может отсутствовать.
func ParseConfig(schedJSON []byte, running string) State {
	var st State
	if len(schedJSON) > 0 {
		var top map[string]json.RawMessage
		if json.Unmarshal(schedJSON, &top) == nil {
			if raw, ok := top[SchedName]; ok {
				st.Exists = true
				parseActionsJSON(raw, &st)
			} else if inner, ok := top["schedule"]; ok { // {"schedule":{"rebootrouter":…}}
				var m map[string]json.RawMessage
				if json.Unmarshal(inner, &m) == nil {
					if raw, ok := m[SchedName]; ok {
						st.Exists = true
						parseActionsJSON(raw, &st)
					}
				}
			}
		}
	}
	if running != "" {
		parseRunning(running, &st)
	}
	return st
}

func parseActionsJSON(raw json.RawMessage, st *State) {
	var obj struct {
		Action json.RawMessage `json:"action"`
	}
	if json.Unmarshal(raw, &obj) != nil || len(obj.Action) == 0 {
		return
	}
	var list []map[string]any
	if json.Unmarshal(obj.Action, &list) != nil {
		var one map[string]any
		if json.Unmarshal(obj.Action, &one) == nil {
			list = []map[string]any{one}
		}
	}
	var starts []action
	for _, a := range list {
		kind, _ := a["action"].(string)
		if kind == "" {
			kind, _ = a["type"].(string)
		}
		if kind != "start" {
			continue
		}
		ac := action{kind: kind}
		ac.min, _ = toInt(a["min"])
		ac.hour, _ = toInt(a["hour"])
		ac.dow = dowString(a["dow"])
		if t, ok := a["time"].(string); ok && a["min"] == nil { // show schedule: "time":"03:00"
			if h, m, err := ParseTime(t); err == nil {
				ac.hour, ac.min = h, m
			}
			if d, ok := a["dow"].(string); ok {
				ac.dow = dowName(d)
			}
		}
		starts = append(starts, ac)
	}
	applyStarts(starts, st)
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case string:
		n, err := strconv.Atoi(t)
		return n, err == nil
	}
	return 0, false
}

func dowString(v any) string {
	switch t := v.(type) {
	case string:
		return NormDays(t)
	case float64:
		return NormDays(strconv.Itoa(int(t)))
	case []any:
		var s []string
		for _, x := range t {
			s = append(s, fmt.Sprint(x))
		}
		return NormDays(strings.Join(s, ","))
	}
	return "*"
}

func dowName(d string) string {
	m := map[string]string{"sun": "0", "mon": "1", "tue": "2", "wed": "3", "thu": "4", "fri": "5", "sat": "6"}
	if v, ok := m[strings.ToLower(d)]; ok {
		return v
	}
	return NormDays(d)
}

func applyStarts(starts []action, st *State) {
	st.Actions = len(starts)
	if len(starts) == 0 {
		return
	}
	st.Plan = Plan{Hour: starts[0].hour, Min: starts[0].min, Days: starts[0].dow}
	if len(starts) > 1 {
		var parts []string
		for _, s := range starts {
			parts = append(parts, fmt.Sprintf("%02d:%02d %s", s.hour, s.min, DaysText(s.dow)))
		}
		st.Other = strings.Join(parts, "; ")
	}
}

// parseRunning: строки running-config.
//
//	schedule rebootrouter
//	    action start 30 3 *
//	    action stop 31 3 *
//	!
//	system reboot schedule rebootrouter
func parseRunning(cfg string, st *State) {
	inSched := false
	var starts []action
	sawSched := false
	attached := false
	for _, l := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(l)
		f := strings.Fields(t)
		if len(f) >= 4 && f[0] == "system" && f[1] == "reboot" && f[2] == "schedule" {
			attached = f[3] == SchedName
			continue
		}
		if len(f) == 2 && f[0] == "schedule" {
			inSched = f[1] == SchedName
			if inSched {
				sawSched = true
			}
			continue
		}
		if inSched && len(f) >= 5 && f[0] == "action" && f[1] == "start" {
			m, _ := strconv.Atoi(f[2])
			h, _ := strconv.Atoi(f[3])
			starts = append(starts, action{kind: "start", min: m, hour: h, dow: NormDays(f[4])})
		}
		if t == "!" {
			inSched = false
		}
	}
	st.AttachOK = true
	st.Attached = attached
	if sawSched {
		st.Exists = true
		if st.Actions == 0 {
			applyStarts(starts, st)
		}
	}
}

// Summary — текст текущего состояния для пользователя.
func (s State) Summary() string {
	switch {
	case !s.Exists && !s.Attached:
		return "Перезагрузка по расписанию не настроена."
	case s.Exists && s.AttachOK && !s.Attached:
		return fmt.Sprintf("Расписание «%s» есть (%s, %s), но перезагрузка по нему выключена.", SchedName, s.Plan.TimeText(), DaysText(s.Plan.Days))
	case !s.Exists && s.Attached:
		return "Перезагрузка назначена на расписание «" + SchedName + "», но само расписание не найдено."
	}
	t := fmt.Sprintf("Перезагрузка по расписанию: %s, %s.", s.Plan.TimeText(), DaysText(s.Plan.Days))
	if !s.AttachOK {
		t += "\n(Включена ли она, определить не удалось.)"
	}
	if s.Other != "" {
		t += "\nВ расписании несколько интервалов: " + s.Other
	}
	return t
}

// Session выполняет последовательность команд CLI в одном сеансе (контекст подрежима сохраняется).
type Session func(ctx context.Context, cmds []string) (string, error)
