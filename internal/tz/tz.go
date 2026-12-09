// Package tz: часовой пояс роутера. Демон на Entware не видит пояс: /etc/localtime у Keenetic — не файл
// зоны, а ссылка на /var/TZ со строкой вида "MSK-3", и Go в таком случае молча берёт UTC. Из-за этого
// «доступ открыт до …» и тихие часы показывали время по Гринвичу. Пояс берём из RCI (show clock date),
// иначе из настройки tz.offset / известных зон, иначе московский — так у большинства пользователей.
package tz

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MSK — запасной вариант.
var MSK = time.FixedZone("MSK", 3*3600)

type clockJSON struct {
	DST string `json:"dst"`
	TZ  []struct {
		Locality  string `json:"locality"`
		StdOffset int    `json:"stdoffset"`
		DstOffset int    `json:"dstoffset"`
		UsesDST   bool   `json:"usesdst"`
		Rule      string `json:"rule"`
	} `json:"tz"`
}

// FromClock разбирает ответ RCI show/clock/date. Летнее время учитывается, если роутер сейчас его применяет.
func FromClock(raw []byte) (*time.Location, error) {
	var c clockJSON
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if len(c.TZ) == 0 {
		return nil, fmt.Errorf("в ответе нет часового пояса")
	}
	z := c.TZ[0]
	off := z.StdOffset
	if z.UsesDST && c.DST != "" && c.DST != "inactive" {
		off += z.DstOffset
	}
	return time.FixedZone(abbr(z.Rule, z.Locality, off), off), nil
}

// abbr — короткое имя пояса: «MSK» из правила «MSK-3»; без правила — UTC±N.
func abbr(rule, locality string, off int) string {
	i := 0
	for i < len(rule) && (rule[i] >= 'A' && rule[i] <= 'Z' || rule[i] >= 'a' && rule[i] <= 'z') {
		i++
	}
	if i >= 3 {
		return strings.ToUpper(rule[:i])
	}
	return UTCName(off)
}

// UTCName — «UTC+3», «UTC-4», «UTC+5:30».
func UTCName(off int) string {
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	h, m := off/3600, off%3600/60
	if m != 0 {
		return fmt.Sprintf("UTC%s%d:%02d", sign, h, m)
	}
	return fmt.Sprintf("UTC%s%d", sign, h)
}

// FromOffset — пояс из настройки «+3», "3", "+05:30", "UTC+3", "МСК"/"MSK".
func FromOffset(s string) (*time.Location, bool) {
	s = strings.TrimSpace(strings.ToUpper(s))
	switch s {
	case "":
		return nil, false
	case "MSK", "МСК":
		return MSK, true
	}
	s = strings.TrimPrefix(s, "UTC")
	sign := 1
	switch {
	case strings.HasPrefix(s, "-"):
		sign, s = -1, s[1:]
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	}
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		m = 0
		if _, err := fmt.Sscanf(s, "%d", &h); err != nil {
			return nil, false
		}
	}
	if h > 14 || m > 59 {
		return nil, false
	}
	off := sign * (h*3600 + m*60)
	if off == 3*3600 {
		return MSK, true
	}
	return time.FixedZone(UTCName(off), off), true
}

// Pick выбирает пояс: RCI → настройка → системный (если он не UTC) → московский.
func Pick(clock []byte, cfgOffset string, system *time.Location) (*time.Location, string) {
	if len(clock) > 0 {
		if l, err := FromClock(clock); err == nil {
			return l, "роутер (RCI)"
		}
	}
	if l, ok := FromOffset(cfgOffset); ok {
		return l, "настройка tz.offset"
	}
	if system != nil {
		if _, off := time.Now().In(system).Zone(); off != 0 {
			return system, "система"
		}
	}
	return MSK, "по умолчанию (МСК)"
}

// Label — «15:04 МСК»; для остальных поясов «15:04 UTC+5».
func Label(t time.Time) string {
	return t.In(time.Local).Format("15:04") + " " + Zone(t)
}

// LabelDate — «09.12 15:04 МСК».
func LabelDate(t time.Time) string {
	return t.In(time.Local).Format("02.01 15:04") + " " + Zone(t)
}

// Zone — подпись пояса: МСК или UTC+N.
func Zone(t time.Time) string {
	name, off := t.In(time.Local).Zone()
	if name == "MSK" && off == 3*3600 {
		return "МСК"
	}
	return UTCName(off)
}
