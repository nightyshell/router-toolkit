// Package render превращает ответы RCI (JSON) в короткие карточки для Telegram (HTML).
//
// Форматы реальных ответов RCI известны не полностью (см. docs/BOT.md), поэтому разбор
// терпимый: поля ищутся по нескольким вероятным именам, неизвестное пропускается, а при полном
// непонимании выдаётся общий краткий вид. Исходный ответ всегда доступен кнопкой «Сырой ответ».
package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/textx"
)

type obj = map[string]any

// Parse разбирает JSON; если корень — строка с JSON внутри (так отвечает show/wans), разворачивает её.
func Parse(raw []byte) any {
	var v any
	for i := 0; i < 3; i++ {
		d := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
		d.UseNumber()
		v = nil
		if err := d.Decode(&v); err != nil {
			return nil
		}
		s, ok := v.(string)
		if !ok {
			return v
		}
		raw = []byte(s)
	}
	return v
}

func norm(k string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(k))
}

// get — значение по первому найденному ключу (без учёта регистра, дефисов и подчёркиваний).
func get(m obj, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	for _, k := range keys {
		nk := norm(k)
		for mk, v := range m {
			if norm(mk) == nk {
				return v
			}
		}
	}
	return nil
}

// deep ищет ключ на любой глубине (ширина-вперёд по глубине ≤ 4), порядок обхода детерминирован.
func deep(v any, keys ...string) any {
	return deepN(v, 4, keys)
}

func deepN(v any, n int, keys []string) any {
	m, ok := v.(obj)
	if !ok || n < 0 {
		return nil
	}
	if x := get(m, keys...); x != nil {
		return x
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if x := deepN(m[k], n-1, keys); x != nil {
			return x
		}
	}
	return nil
}

func asObj(v any) obj { m, _ := v.(obj); return m }

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case obj:
		// объект-ссылка: имя/описание/id
		for _, k := range []string{"name", "description", "id", "interface"} {
			if s := str(t[k]); s != "" {
				return s
			}
		}
	}
	return ""
}

func num(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case float64:
		return t, true
	case string:
		t = strings.TrimSpace(t)
		f, err := strconv.ParseFloat(t, 64)
		if err != nil {
			// KeenOS 5 отдаёт размеры строками с единицей: "vm-rss": "708 kB"
			if a, unit, ok := strings.Cut(t, " "); ok && len(unit) <= 3 {
				f, err = strconv.ParseFloat(a, 64)
			}
		}
		return f, err == nil
	}
	return 0, false
}

// yes: true/"yes"/"true"/"up"/1; known=false если поля нет.
func yes(v any) (val, known bool) {
	switch t := v.(type) {
	case nil:
		return false, false
	case bool:
		return t, true
	case json.Number:
		f, _ := t.Float64()
		return f != 0, true
	case string:
		switch strings.ToLower(t) {
		case "yes", "true", "up", "1", "on", "connected":
			return true, true
		case "no", "false", "down", "0", "off", "disconnected", "":
			return false, true
		}
	}
	return false, false
}

// rows находит список объектов: сам массив; объект-«словарь» из объектов (ключ кладётся в "_key");
// либо массив/словарь по одному из предпочтительных ключей.
func rows(v any, prefer ...string) []obj {
	switch t := v.(type) {
	case []any:
		var out []obj
		for _, e := range t {
			if m, ok := e.(obj); ok {
				out = append(out, m)
			}
		}
		if len(out) > 0 || len(t) == 0 {
			return out
		}
	case obj:
		if x := get(t, prefer...); x != nil && len(prefer) > 0 {
			if r := rows(x); r != nil {
				return r
			}
		}
		// словарь объектов
		keys := make([]string, 0, len(t))
		allObj := len(t) > 0
		for k, e := range t {
			keys = append(keys, k)
			if _, ok := e.(obj); !ok {
				allObj = false
			}
		}
		if allObj {
			sort.Strings(keys)
			var out []obj
			for _, k := range keys {
				m := copyObj(t[k].(obj))
				if _, has := m["_key"]; !has {
					m["_key"] = k
				}
				out = append(out, m)
			}
			return out
		}
		// единственный вложенный массив/словарь
		names := make([]string, 0, len(t))
		for k := range t {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			switch t[k].(type) {
			case []any, obj:
				if r := rows(t[k]); len(r) > 0 {
					return r
				}
			}
		}
	}
	return nil
}

func copyObj(m obj) obj {
	o := make(obj, len(m)+1)
	for k, v := range m {
		o[k] = v
	}
	return o
}

// ---- форматирование ----

// Esc экранирует текст для parse_mode=HTML.
func Esc(s string) string { return html.EscapeString(textx.CleanLine(s)) }

func b(s string) string    { return "<b>" + Esc(s) + "</b>" }
func code(s string) string { return "<code>" + Esc(s) + "</code>" }

// MB: байты (или КиБ при kib) → «123 МБ».
func mb(v float64, kib bool) string {
	if kib {
		v *= 1024
	}
	return fmt.Sprintf("%d МБ", int(math.Round(v/1048576)))
}

// Uptime: секунды → «3д 4ч 12м».
func Uptime(sec float64) string {
	s := int64(sec)
	d, h, m := s/86400, s%86400/3600, s%3600/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dд %dч %dм", d, h, m)
	case h > 0:
		return fmt.Sprintf("%dч %dм", h, m)
	}
	return fmt.Sprintf("%dм", m)
}

// HM: секунды → «чч:мм».
func HM(sec float64) string {
	s := int64(sec)
	return fmt.Sprintf("%d:%02d", s/3600, s%3600/60)
}

func ok(v bool) string {
	if v {
		return "✅"
	}
	return "❌"
}

// Doc собирает HTML-карточку построчно.
type Doc struct{ lines []string }

func (d *Doc) Title(s string)  { d.lines = append(d.lines, "<b>"+Esc(s)+"</b>") }
func (d *Doc) Raw(html string) { d.lines = append(d.lines, html) }
func (d *Doc) Blank()          { d.lines = append(d.lines, "") }

// KV добавляет «Ключ: значение», пропуская пустые значения.
func (d *Doc) KV(k, v string) {
	if strings.TrimSpace(v) == "" {
		return
	}
	d.lines = append(d.lines, Esc(k)+": <b>"+Esc(v)+"</b>")
}
func (d *Doc) Empty() bool    { return len(d.lines) == 0 }
func (d *Doc) String() string { return strings.Join(d.lines, "\n") }

// Pre — как Table, но одной моноширинной вставкой <pre> (без промежутков между строками).
func (d *Doc) Pre(maxw []int, rows [][]string) {
	var t Doc
	t.Table(maxw, rows)
	var lines []string
	for _, l := range t.lines {
		lines = append(lines, strings.TrimSuffix(strings.TrimPrefix(l, "<code>"), "</code>"))
	}
	d.lines = append(d.lines, "<pre>"+strings.Join(lines, "\n")+"</pre>")
}

// Table выводит строки моноширинным текстом: колонки выравниваются, длинные ячейки обрезаются.
func (d *Doc) Table(maxw []int, rows [][]string) {
	w := make([]int, len(maxw))
	cells := make([][]string, len(rows))
	for i, r := range rows {
		cells[i] = make([]string, len(r))
		for j, c := range r {
			c = textx.CleanLine(c)
			if j < len(maxw) && maxw[j] > 0 {
				c = textx.TruncRunes(c, maxw[j])
			}
			cells[i][j] = c
			if n := textx.Runes(c); j < len(w) && n > w[j] {
				w[j] = n
			}
		}
	}
	for _, r := range cells {
		var sb strings.Builder
		for j, c := range r {
			sb.WriteString(c)
			if j < len(r)-1 && j < len(w) {
				sb.WriteString(strings.Repeat(" ", w[j]-textx.Runes(c)+1))
			}
		}
		d.lines = append(d.lines, "<code>"+Esc(sb.String())+"</code>")
	}
}

// Generic — запасной вид: до max строк «ключ: значение» по скалярным полям (глубина ≤ 2).
func Generic(v any, max int) string {
	var d Doc
	n := 0
	var walk func(prefix string, v any, depth int)
	walk = func(prefix string, v any, depth int) {
		if n >= max {
			return
		}
		switch t := v.(type) {
		case obj:
			names := make([]string, 0, len(t))
			for k := range t {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				if depth >= 2 {
					if s := str(t[k]); s != "" {
						walk(prefix+k+".", t[k], depth+1)
					}
					continue
				}
				walk(prefix+k+".", t[k], depth+1)
			}
		case []any:
			d.KV(strings.TrimSuffix(prefix, "."), fmt.Sprintf("%d элем.", len(t)))
			n++
		default:
			if s := str(t); s != "" {
				d.KV(strings.TrimSuffix(prefix, "."), s)
				n++
			}
		}
	}
	walk("", v, 0)
	if d.Empty() {
		return "нет данных"
	}
	return d.String()
}
