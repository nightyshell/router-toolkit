package keenetic

import (
	"encoding/json"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"sort"
	"strings"
)

// Component — поля списка components/list, нужные компактному выводу.
// Форма подтверждена выводом `rtk router components` на KeenOS 5.1.10
// (карта component.<имя> с description.{RU,EN}, installed, queued, size, group, version).
// Поля script[] намеренно не разбираются и не показываются.
type Component struct {
	ID          string
	Version     string
	Installed   string // версия установленного, пусто = не установлен
	Queued      bool
	Size        int64
	Group       string
	Description string
}

func ParseComponents(raw []byte) []Component {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return nil
	}
	m := findComponentMap(root)
	if m == nil {
		return nil
	}
	out := make([]Component, 0, len(m))
	for id, v := range m {
		obj, ok := v.(map[string]any)
		if !ok {
			continue
		}
		c := Component{ID: id}
		c.Version = jsonString(obj["version"])
		c.Installed = jsonString(obj["installed"])
		c.Queued = jsonYes(obj["queued"])
		c.Group = jsonString(obj["group"])
		c.Size = jsonInt(obj["size"])
		c.Description = locText(obj["description"])
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func findComponentMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		if c, ok := t["component"].(map[string]any); ok {
			return c
		}
		// уже карта компонентов?
		if looksLikeComponentMap(t) {
			return t
		}
		for _, c := range t {
			if m := findComponentMap(c); m != nil {
				return m
			}
		}
	case []any:
		for _, c := range t {
			if m := findComponentMap(c); m != nil {
				return m
			}
		}
	}
	return nil
}

func looksLikeComponentMap(m map[string]any) bool {
	for _, v := range m {
		obj, ok := v.(map[string]any)
		if !ok {
			return false
		}
		_, hasV := obj["version"]
		_, hasI := obj["installed"]
		if hasV || hasI || obj["description"] != nil {
			return true
		}
	}
	return false
}

func locText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if s := jsonString(t["RU"]); s != "" {
			return s
		}
		if s := jsonString(t["EN"]); s != "" {
			return s
		}
	}
	return ""
}

func jsonInt(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case json.Number:
		n, _ := t.Int64()
		return n
	case string:
		var n int64
		fmt.Sscan(t, &n)
		return n
	}
	return 0
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
}

// FormatComponents — компактный список: установленные, затем доступные.
// Скрипты и длинные details не выводятся. limit — обрезка для Telegram (0 = без обрезки).
func FormatComponents(raw []byte, limit int) string {
	list := ParseComponents(raw)
	if len(list) == 0 {
		// не JSON списка — отдаём как есть (например запасной show/version)
		s := strings.TrimSpace(string(raw))
		if limit > 0 && len(s) > limit {
			s = textx.TruncBytes(s, limit, "\n…(обрезано)")
		}
		return s
	}
	var inst, avail []Component
	for _, c := range list {
		if c.Installed != "" {
			inst = append(inst, c)
		} else {
			avail = append(avail, c)
		}
	}
	var b strings.Builder
	writeGroup := func(title string, cs []Component, mark string) {
		fmt.Fprintf(&b, "%s (%d):\n", title, len(cs))
		for _, c := range cs {
			ver := c.Installed
			if ver == "" {
				ver = c.Version
			}
			q := ""
			if c.Queued {
				q = " queued"
			}
			grp := c.Group
			if grp != "" {
				grp = " " + grp
			}
			desc := c.Description
			if desc != "" {
				desc = " — " + desc
			}
			fmt.Fprintf(&b, "%s %-22s %-18s %8s%s%s%s\n", mark, c.ID, ver, humanSize(c.Size), q, grp, desc)
		}
	}
	writeGroup("Установленные", inst, "✔")
	if len(avail) > 0 {
		writeGroup("Доступные", avail, "○")
	}
	s := strings.TrimRight(b.String(), "\n")
	if limit > 0 && len(s) > limit {
		s = textx.TruncBytes(s, limit, "\n…(обрезано, полный список: rtk router components — без лимита; сырой JSON: rtk router components --raw)")
	}
	return s
}
