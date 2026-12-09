package tz

import (
	"testing"
	"time"
)

const moscow = `{"dst":"inactive","tz":[{"locality":"Europe/Moscow","stdoffset":10800,"dstoffset":0,"usesdst":false,"rule":"MSK-3"}]}`
const berlinSummer = `{"dst":"active","tz":[{"locality":"Europe/Berlin","stdoffset":3600,"dstoffset":3600,"usesdst":true,"rule":"CET-1CEST,M3.5.0,M10.5.0/3"}]}`

func TestFromClock(t *testing.T) {
	l, err := FromClock([]byte(moscow))
	if err != nil {
		t.Fatal(err)
	}
	n, off := time.Unix(0, 0).In(l).Zone()
	if n != "MSK" || off != 10800 {
		t.Fatal(n, off)
	}
	l, _ = FromClock([]byte(berlinSummer))
	n, off = time.Unix(0, 0).In(l).Zone()
	if n != "CET" || off != 7200 {
		t.Fatal(n, off)
	}
	if _, err := FromClock([]byte(`{}`)); err == nil {
		t.Fatal("пустой ответ должен быть ошибкой")
	}
}

func TestPickAndLabel(t *testing.T) {
	l, src := Pick(nil, "", time.UTC)
	if l != MSK || src == "" {
		t.Fatal(l, src)
	}
	l, _ = Pick(nil, "+5", time.UTC)
	if _, off := time.Now().In(l).Zone(); off != 5*3600 {
		t.Fatal(off)
	}
	l, _ = Pick([]byte(moscow), "+5", time.UTC)
	if l.String() != "MSK" {
		t.Fatal(l)
	}
	old := time.Local
	defer func() { time.Local = old }()
	time.Local = MSK
	ts := time.Date(2026, 12, 9, 9, 19, 0, 0, time.UTC)
	if got := Label(ts); got != "12:19 МСК" {
		t.Fatal(got)
	}
	time.Local = time.FixedZone("x", 5*3600+1800)
	if got := LabelDate(ts); got != "09.12 14:49 UTC+5:30" {
		t.Fatal(got)
	}
}

func TestFromOffset(t *testing.T) {
	for in, want := range map[string]int{"3": 10800, "+3": 10800, "UTC+5": 18000, "-4": -14400, "+05:30": 19800, "msk": 10800} {
		l, ok := FromOffset(in)
		if !ok {
			t.Fatal(in)
		}
		if _, off := time.Now().In(l).Zone(); off != want {
			t.Fatal(in, off)
		}
	}
	if _, ok := FromOffset("abc"); ok {
		t.Fatal("abc")
	}
}
