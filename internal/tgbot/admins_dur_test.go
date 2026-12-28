package tgbot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAdminsDurationPresets(t *testing.T) {
	want := []string{"Бессрочно", "1 час", "3 часа", "6 часов", "12 часов", "1 день", "2 дня", "3 дня", "5 дней", "7 дней", "14 дней", "21 день", "30 дней", "2 месяца", "3 месяца", "6 месяцев", "9 месяцев", "1 год"}
	if len(admDurations) != len(want) {
		t.Fatalf("сроков %d, ожидалось %d", len(admDurations), len(want))
	}
	for i, w := range want {
		if admDurations[i].Label != w {
			t.Fatalf("срок %d: %q, ожидалось %q", i, admDurations[i].Label, w)
		}
		if n := len("w:adt:" + admDurations[i].Code); n >= 64 {
			t.Fatalf("callback слишком длинный: %d", n)
		}
	}
	// календарные месяцы и год, а не 30-дневные отрезки
	base := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC).Unix()
	for code, exp := range map[string]time.Time{
		"2m": time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC),
		"1y": time.Date(2027, 1, 31, 12, 0, 0, 0, time.UTC),
	} {
		d, ok := admDuration(code)
		if !ok || d.until(base) != exp.Unix() {
			t.Fatalf("%s: %d, ожидалось %d", code, d.until(base), exp.Unix())
		}
	}
	if d, _ := admDuration("0"); d.timed() || d.until(base) != 0 {
		t.Fatal("Бессрочно должно быть без срока")
	}
	// старые записи: бессрочный доступ хранится как until=0
	var a adminRec
	if err := json.Unmarshal([]byte(`{"id":2002,"until":0}`), &a); err != nil || a.Until != 0 {
		t.Fatalf("старая запись: %+v %v", a, err)
	}

	e := newAdmEnv(t, "")
	b := e.b
	b.admAskDuration(t.Context(), tOwner, 0, admCand{ID: tAdm, Name: "Тест"})
	c, _ := e.m.last("editMessageText")
	if c.Method == "" {
		c, _ = e.m.last("sendMessage")
	}
	var mk struct {
		Rows [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal([]byte(c.Form["reply_markup"]), &mk); err != nil {
		t.Fatal(err, c.Form["reply_markup"])
	}
	if len(mk.Rows) == 0 || len(mk.Rows[0]) != 1 || mk.Rows[0][0].Text != "Бессрочно" {
		t.Fatalf("первый ряд должен быть только «Бессрочно»: %s", c.Form["reply_markup"])
	}
	for _, r := range mk.Rows[1 : len(mk.Rows)-1] {
		if len(r) > 3 || len(r) == 0 {
			t.Fatalf("в ряду %d кнопок: %s", len(r), c.Form["reply_markup"])
		}
	}
	if strings.Contains(c.Form["reply_markup"], "Навсегда") {
		t.Fatal("осталось «Навсегда»")
	}
}
