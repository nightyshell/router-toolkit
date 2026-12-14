package render

import (
	"strings"
	"testing"
)

func TestFormatters(t *testing.T) {
	for in, want := range map[float64]string{43900: "44 кбит/с", 37900: "38 кбит/с", 0: "0 бит/с", 1201e6: "1,2 Гбит/с", 3e6: "3 Мбит/с"} {
		if got := Bits(in); got != want {
			t.Errorf("Bits(%v)=%q", in, got)
		}
	}
	if got := Bytes(2.23 * (1 << 30)); got != "2,2 ГБ" {
		t.Error(got)
	}
	if Bar(57, 8) != "🟩🟩🟩🟩🟩⬜⬜⬜" || Bar(150, 4) != "🟥🟥🟥🟥" || Bar(-1, 3) != "⬜⬜⬜" {
		t.Error(Bar(57, 8))
	}
	if Bar(75, 8) != "🟨🟨🟨🟨🟨🟨⬜⬜" || Bar(95, 8) != "🟥🟥🟥🟥🟥🟥🟥⬜" || Bar(2, 8) != "🟩⬜⬜⬜⬜⬜⬜⬜" ||
		Bar(99, 8) != "🟥🟥🟥🟥🟥🟥🟥⬜" {
		t.Error(Bar(75, 8), Bar(95, 8), Bar(2, 8), Bar(99, 8))
	}
	if got := FlashLine(98*(1<<20)/10, 665*(1<<20)/10, false, "ubifs"); got != "💾 <b>Entware</b> 🟨🟨🟨🟨🟨🟨🟨⬜\n   своб. 9,8/66,5 МиБ" {
		t.Error(got)
	}
	if Band(3) != "2,4 ГГц" || Band(52) != "5 ГГц" || Band(0) != "" {
		t.Error("band")
	}
}

func TestSysMonitorFixture(t *testing.T) {
	ifs := fixture(t, "show_interface")
	d := SysMonData{
		System: fixture(t, "show_system"), Ifaces: ifs, Hotspot: fixture(t, "show_ip_hotspot"),
		Internet: []byte(`{"internet":true,"gateway":{"accessible":true}}`),
		Version:  []byte(`{"release":"5.1.10","title":"5.1.10","description":"Test Router"}`),
		IfStats:  map[string]IfStat{"WifiMaster1/WifiStation0": {RxBytes: 2 << 30, TxBytes: 400 << 20, RxBps: 43900, TxBps: 98500, HasRate: true}},
		Now:      "09.12.2026 21:35",
	}
	s := SysMonitor(d)
	for _, w := range []string{"Системный монитор", "Интернет</b>: ✅", "Upstream", "Wi-Fi 5 ГГц", "основное", "192.168.1.38", "-21 дБм",
		"802.11ax · 80 МГц · 1201 Мбит/с", "↓ 44 кбит/с", "229/512 МБ", "Активные соединения: <b>129 / 32768", "KeeneticOS 5.1.10 · Test Router",
		"• <b>Home network</b>", "Wi-Fi 0, проводные 1", "HomeNet", "2,4 ГГц: канал 3", "5 ГГц: канал 52", "1 🟩", "1 1G FDX", "Время работы",
		"<b>CPU</b> ", "🟩", "<b>RAM</b> "} {
		if !strings.Contains(s, w) {
			t.Errorf("нет %q в\n%s", w, s)
		}
	}
	if strings.Count(s, "<code>") != strings.Count(s, "</code>") {
		t.Fatal("разметка")
	}
}

func TestSysMonitorEmpty(t *testing.T) {
	s := SysMonitor(SysMonData{})
	if !strings.Contains(s, "нет данных") {
		t.Fatal(s)
	}
}

const hostsA = `{"host":[
 {"mac":"02:00:00:00:00:11","ip":"192.168.10.2","name":"phone","active":true,"rxbytes":1000,"txbytes":500,"interface":{"id":"Bridge0"},"ssid":"HomeNet","ap":"WifiMaster1/AccessPoint0","rssi":-48,"txrate":866},
 {"mac":"02:00:00:00:00:12","ip":"192.168.10.3","name":"tv","active":true,"rxbytes":5000000,"txbytes":100000,"interface":{"id":"Bridge0"},"port":"2"},
 {"mac":"02:00:00:00:00:13","ip":"192.168.10.4","hostname":"old","active":false,"rxbytes":9000,"txbytes":9000,"interface":{"id":"Bridge0"}}]}`
const hostsB = `{"host":[
 {"mac":"02:00:00:00:00:11","ip":"192.168.10.2","name":"phone","active":true,"rxbytes":1000126000,"txbytes":25500,"interface":{"id":"Bridge0"},"ssid":"HomeNet","ap":"WifiMaster1/AccessPoint0","rssi":-48},
 {"mac":"02:00:00:00:00:12","ip":"192.168.10.3","name":"tv","active":true,"rxbytes":5250000,"txbytes":100000,"interface":{"id":"Bridge0"},"port":"2"},
 {"mac":"02:00:00:00:00:13","ip":"192.168.10.4","hostname":"old","active":false,"rxbytes":9000,"txbytes":9000,"interface":{"id":"Bridge0"}}]}`

func TestTrafficMonitor(t *testing.T) {
	a, b := ParseHostsT([]byte(hostsA)), ParseHostsT([]byte(hostsB))
	s, more := TrafficMonitor(TrafficData{Cur: b, Prev: a, DT: 10, Mode: "s", Limit: 1})
	if !more || !strings.Contains(s, "phone") || strings.Contains(s, "tv") || !strings.Contains(s, "за последние 10 с") {
		t.Fatalf("скорость, топ-1: %v\n%s", more, s)
	}
	if !strings.Contains(s, "800 Мбит/с") { // (1000126000-1000)*8/10
		t.Fatalf("скорость phone:\n%s", s)
	}
	s, more = TrafficMonitor(TrafficData{Cur: b, Prev: a, DT: 10, Mode: "s", Limit: 5})
	if more || !strings.Contains(s, "tv") || strings.Contains(s, "old") {
		t.Fatalf("скорость, все:\n%s", s)
	}
	s, _ = TrafficMonitor(TrafficData{Cur: b, Mode: "v", Limit: 5})
	if !strings.Contains(s, "Объём") || !strings.Contains(s, "954 МБ") || !strings.Contains(s, "old") {
		t.Fatalf("объём:\n%s", s)
	}
	s, _ = TrafficMonitor(TrafficData{Cur: b, Mode: "s"})
	if !strings.Contains(s, "второй замер") {
		t.Fatal(s)
	}
}

func TestWifiMonitor(t *testing.T) {
	ifs := fixture(t, "show_interface")
	assoc := []byte(`{"station":[{"mac":"02:00:00:00:00:11","ap":"WifiMaster1/AccessPoint0","rssi":-48,"txrate":866,"uptime":3600,"mode":"11ax"},
	  {"mac":"02:00:00:00:00:99","ap":"WifiMaster0/AccessPoint0","rssi":-80,"txrate":72}]}`)
	s, more := WifiMonitor(WifiData{Ifaces: ifs, Assoc: assoc, Hotspot: []byte(hostsA), Limit: 1})
	for _, w := range []string{"2,4 ГГц</b>: канал <b>3</b>, полоса 40 МГц", "клиентов <b>1", "5 ГГц</b>: канал <b>52</b>, полоса 80 МГц",
		"🌡 62°C", "HomeNet", "Клиенты</b>: 2", "phone", "🟩🟩🟩🟩 -48 дБм", "866 Мбит/с", "не отдаёт"} {
		if !strings.Contains(s, w) {
			t.Errorf("нет %q в\n%s", w, s)
		}
	}
	if !more || strings.Contains(s, "02:00:00:00:00:99") {
		t.Fatalf("лимит: %v\n%s", more, s)
	}
	// без show/associations — клиенты из hotspot
	s, _ = WifiMonitor(WifiData{Ifaces: ifs, Hotspot: []byte(hostsA)})
	if !strings.Contains(s, "phone") || strings.Contains(s, "tv") {
		t.Fatal(s)
	}
	if s, _ := WifiMonitor(WifiData{}); !strings.Contains(s, "не найдены") {
		t.Fatal(s)
	}
}

func TestParseIfStat(t *testing.T) {
	st, ok := ParseIfStat([]byte(`{"rxpackets":1,"rxbytes":2048,"txbytes":"1024"}`))
	if !ok || st.RxBytes != 2048 || st.TxBytes != 1024 || st.HasRate {
		t.Fatal(st)
	}
	if _, ok := ParseIfStat([]byte(`{"x":1}`)); ok {
		t.Fatal("ложное ok")
	}
}
