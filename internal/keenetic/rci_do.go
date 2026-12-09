package keenetic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Do — произвольный запрос к RCI. Возвращает код ответа и сырое тело.
func (r *RCI) Do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.Base+"/"+strings.TrimPrefix(path, "/"), rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, err
}

// Attempt — результат одной попытки подбора формата запроса.
type Attempt struct {
	Name string
	OK   bool
	Note string
}

func (a Attempt) String() string {
	m := "❌"
	if a.OK {
		m = "✅"
	}
	return fmt.Sprintf("%s %s %s", m, a.Name, a.Note)
}

func trunc(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		s = textx.TruncBytes(s, n, "…")
	}
	return s
}

// poll: фоновый процесс RCI. После POST ответ {"continued":true} означает «ещё работает»:
// опрашиваем GET того же ресурса раз в секунду, пока не придёт ответ без continued
// (Eralde/rci-tools docs/RCI_API.md §4, форум Keenetic «Вопросы по /rci»).
func (r *RCI) poll(ctx context.Context, path string, first []byte, maxWait time.Duration) ([]byte, error) {
	cur := first
	deadline := time.Now().Add(maxWait)
	for isContinued(cur) {
		if time.Now().After(deadline) {
			return cur, fmt.Errorf("процесс не завершился за %v", maxWait)
		}
		select {
		case <-ctx.Done():
			return cur, ctx.Err()
		case <-time.After(time.Second):
		}
		code, b, err := r.Do(ctx, "GET", path, nil)
		if err != nil {
			return cur, err
		}
		if code != 200 {
			return cur, fmt.Errorf("GET %s: HTTP %d", path, code)
		}
		cur = b
	}
	return cur, nil
}

func isContinued(b []byte) bool {
	var m struct {
		Continued bool `json:"continued"`
	}
	json.Unmarshal(b, &m)
	return m.Continued
}

func validJSON(b []byte) bool { return json.Valid(bytes.TrimSpace(b)) && len(bytes.TrimSpace(b)) > 2 }

// LogLines: журнал. Перебирает варианты, первый давший записи — выигрывает.
// Варианты (источники — форум Keenetic «Как получить log через REST API», «…через rci»):
//  1. POST /rci/show/log {"once":true,"max-lines":N}
//  2. POST /rci/show [{"log":{"once":true,"max-lines":N}}]
//  3. POST /rci/ [{"show":{"log":{"once":true,"max-lines":N}}}]
//  4. POST /rci/show/log {"max-lines":N} + опрос GET
//  5. ndmc -c "show log N once"
//  6. ndmc -c "show log"
func (r *RCI) LogLines(ctx context.Context, n int) (lines []string, via string, tried []Attempt) {
	type try struct {
		name string
		run  func() ([]byte, error)
	}
	post := func(path, body string) func() ([]byte, error) {
		return func() ([]byte, error) {
			code, b, err := r.Do(ctx, "POST", path, []byte(body))
			if err != nil {
				return nil, err
			}
			if code != 200 {
				return b, fmt.Errorf("HTTP %d %s", code, trunc(b, 80))
			}
			return b, nil
		}
	}
	args := fmt.Sprintf(`"once":true,"max-lines":%d`, n)
	tries := []try{
		{"POST /rci/show/log", post("show/log", "{"+args+"}")},
		{"POST /rci/show [{log}]", post("show", `[{"log":{`+args+`}}]`)},
		{"POST /rci/ [{show:{log}}]", post("", `[{"show":{"log":{`+args+`}}}]`)},
		{"POST+GET-опрос /rci/show/log", func() ([]byte, error) {
			b, err := post("show/log", fmt.Sprintf(`{"max-lines":%d}`, n))()
			if err != nil {
				return nil, err
			}
			defer r.Do(ctx, "DELETE", "show/log", nil) // освободить фоновый процесс
			return r.poll(ctx, "show/log", b, 10*time.Second)
		}},
		{`ndmc "show log N once"`, func() ([]byte, error) {
			o, err := Ndmc(ctx, fmt.Sprintf("show log %d once", n))
			return []byte(o), err
		}},
		{`ndmc "show log"`, func() ([]byte, error) { o, err := Ndmc(ctx, "show log"); return []byte(o), err }},
	}
	for _, t := range tries {
		b, err := t.run()
		if err != nil {
			tried = append(tried, Attempt{t.name, false, err.Error()})
			continue
		}
		ls := ParseLog(b)
		if len(ls) == 0 {
			if bytes.Contains(b, []byte("\n")) && !validJSON(b) { // ndmc: обычный текст
				ls = strings.Split(strings.TrimSpace(string(b)), "\n")
			}
		}
		if len(ls) == 0 {
			tried = append(tried, Attempt{t.name, false, "ответ без записей: " + trunc(b, 80)})
			continue
		}
		tried = append(tried, Attempt{t.name, true, fmt.Sprintf("%d строк", len(ls))})
		if len(ls) > n {
			ls = ls[len(ls)-n:]
		}
		return ls, t.name, tried
	}
	return nil, "", tried
}

// ParseLog: ищет в JSON любые объекты с полями "timestamp" и "message"
// (формат из форума: {"log":{"2389":{"message":{"level","label","message"},"timestamp","ident","id"}}}).
// Порядок — по id.
func ParseLog(b []byte) []string {
	var v any
	if json.Unmarshal(bytes.TrimSpace(b), &v) != nil {
		return nil
	}
	type ent struct {
		id  float64
		txt string
	}
	var es []ent
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if ts, ok := t["timestamp"].(string); ok {
				msg, lvl := "", ""
				switch m := t["message"].(type) {
				case string:
					msg = m
				case map[string]any:
					msg, _ = m["message"].(string)
					lvl, _ = m["label"].(string)
				}
				id, _ := t["id"].(float64)
				es = append(es, ent{id, strings.TrimSpace(fmt.Sprintf("%s %s %s", ts, lvl, strings.TrimSpace(msg)))})
				return
			}
			for _, c := range t {
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	sort.SliceStable(es, func(i, j int) bool { return es[i].id < es[j].id })
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.txt
	}
	return out
}

// Components: сырое тело списка. Это фоновый процесс (POST, затем опрос GET).
// На KeenOS 5.1.10 (Cudy WBR3000UAX, 2026-12-03) сработал первый способ:
// POST /rci/components/list {} + опрос GET до ответа без continued (67758 байт).
// Остальные — запасные.
func (r *RCI) Components(ctx context.Context) (raw []byte, via string, tried []Attempt) {
	code, b, err := r.Do(ctx, "POST", "components/list", []byte("{}"))
	switch {
	case err != nil:
		tried = append(tried, Attempt{"POST+GET-опрос /rci/components/list", false, err.Error()})
	case code != 200:
		tried = append(tried, Attempt{"POST+GET-опрос /rci/components/list", false, fmt.Sprintf("HTTP %d %s", code, trunc(b, 80))})
	default:
		fin, perr := r.poll(ctx, "components/list", b, 40*time.Second)
		if perr == nil && validJSON(fin) {
			tried = append(tried, Attempt{"POST+GET-опрос /rci/components/list", true, fmt.Sprintf("%d байт", len(fin))})
			return fin, "POST+GET-опрос /rci/components/list", tried
		}
		note := "пустой/некорректный ответ"
		if perr != nil {
			note = perr.Error()
		}
		tried = append(tried, Attempt{"POST+GET-опрос /rci/components/list", false, note})
	}
	if o, err := Ndmc(ctx, "components list"); err == nil && strings.TrimSpace(o) != "" {
		tried = append(tried, Attempt{`ndmc "components list"`, true, fmt.Sprintf("%d байт", len(o))})
		return []byte(o), `ndmc "components list"`, tried
	} else {
		note := "пустой ответ"
		if err != nil {
			note = err.Error()
		}
		tried = append(tried, Attempt{`ndmc "components list"`, false, note})
	}
	var v struct {
		Title   string `json:"title"`
		Sandbox string `json:"sandbox"`
		Ndw     struct {
			Components string `json:"components"`
		} `json:"ndw"`
	}
	if r.Get("show/version", &v) == nil && v.Ndw.Components != "" {
		tried = append(tried, Attempt{"запасной: show/version → ndw.components", true, "только установленные компоненты, без проверки обновлений"})
		txt := fmt.Sprintf("Прошивка %s (канал %s)\nУстановленные компоненты:\n%s", v.Title, v.Sandbox, strings.ReplaceAll(v.Ndw.Components, ",", ", "))
		return []byte(txt), "show/version", tried
	}
	return nil, "", tried
}
