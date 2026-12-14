package render

import (
	"encoding/json"
	"math"
	"math/rand"
	"testing"
)

// Стойкость к «неожиданному» JSON: подмена типов значений, null, пустые и огромные числа, NaN-подобные счётчики.
// Карточки не должны паниковать ни при каком ответе RCI (паника в обработчике убивает демона).

func mutate(r *rand.Rand, v any, depth int) any {
	repl := []any{nil, "x", "", 0.0, -1.0, 1e300, -1e300, true, []any{}, map[string]any{}, []any{1.0, "a"}, "1/0", "-5", 4294967296.0}
	switch t := v.(type) {
	case map[string]any:
		for k := range t {
			if r.Intn(5) == 0 {
				t[k] = repl[r.Intn(len(repl))]
			} else {
				t[k] = mutate(r, t[k], depth+1)
			}
		}
		if r.Intn(9) == 0 {
			delete(t, func() string {
				for k := range t {
					return k
				}
				return ""
			}())
		}
	case []any:
		for i := range t {
			if r.Intn(5) == 0 {
				t[i] = repl[r.Intn(len(repl))]
			} else {
				t[i] = mutate(r, t[i], depth+1)
			}
		}
	}
	return v
}

func mutated(t *testing.T, r *rand.Rand, raw []byte) []byte {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if r.Intn(20) == 0 {
		return []byte(`[]`)
	}
	b, _ := json.Marshal(mutate(r, v, 0))
	return b
}

func TestMonitorsHostileJSON(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	ifs, sys, hot := fixture(t, "show_interface"), fixture(t, "show_system"), fixture(t, "show_ip_hotspot")
	ver := []byte(`{"release":"5.1.10","title":"5.1.10","description":"Test Router"}`)
	inet := []byte(`{"internet":true,"gateway":{"accessible":true}}`)
	assoc := []byte(`{"station":[{"mac":"02:00:00:00:00:11","ap":"WifiMaster1/AccessPoint0","rssi":-48,"txrate":866,"uptime":5}]}`)
	junk := [][]byte{nil, []byte(``), []byte(`null`), []byte(`{`), []byte(`[]`), []byte(`{}`), []byte(`"x"`), []byte(`12`), []byte(`{"host":null}`), []byte(`{"host":{}}`), []byte(`{"host":[null,1,"a",[]]}`)}
	st := map[string]IfStat{"WifiMaster1/WifiStation0": {RxBytes: 1 << 62, TxBytes: 1 << 62, RxBps: 1e18, TxBps: -5, HasRate: true}}
	try := func(i int, a, b, c, d, e []byte) {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("паника #%d: %v\nifaces=%s\nsystem=%s\nhotspot=%s", i, p, a, b, c)
			}
		}()
		SysMonitor(SysMonData{System: b, Version: d, Ifaces: a, Internet: e, Hotspot: c, IfStats: st, Now: "x", Flash: "y"})
		hs := ParseHostsT(c)
		hs2 := ParseHostsT(mutated(t, r, hot))
		for _, mode := range []string{"s", "v"} {
			for _, dt := range []float64{0, -1, 1e-9, 3, 1e12} {
				TrafficMonitor(TrafficData{Cur: hs, Prev: hs2, DT: dt, Mode: mode, Limit: 5, Conns: ParseConns(a), IfStats: st})
				TrafficMonitor(TrafficData{Cur: hs2, Prev: hs, DT: dt, Mode: mode, Limit: 0, Conns: ParseConns(a)})
			}
		}
		WifiMonitor(WifiData{Ifaces: a, Assoc: d, Hotspot: c, Limit: 8})
		WifiMonitor(WifiData{Ifaces: a, Assoc: assoc, Hotspot: c, Limit: -3})
		ParsePorts(a)
		ParseRadios(a)
		ParseIfStat(b)
		ParseIfStat(c)
	}
	for _, x := range junk {
		for _, y := range junk {
			try(-1, x, y, x, y, x)
		}
	}
	for i := 0; i < 500; i++ {
		try(i, mutated(t, r, ifs), mutated(t, r, sys), mutated(t, r, hot), mutated(t, r, ver), mutated(t, r, inet))
	}
	for _, p := range []float64{-1, 0, 1, 50, 100, 101} {
		Bar(p, 0)
		Bar(p, 8)
	}
	for _, p := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		Bar(p, 8)
	}
}
