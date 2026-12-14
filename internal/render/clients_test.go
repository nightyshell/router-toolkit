package render

import (
	"strings"
	"testing"
)

const hotspotJSON = `{"host":[
 {"mac":"02:00:00:00:00:11","hostname":"phone-x","name":"","ip":"192.168.10.11","registered":false,"access":"permit","link":"up","interface":{"id":"Bridge0","name":"Bridge0","description":"Home"},"ap":"WifiMaster1/AccessPoint0","ssid":"TestNet","rxbytes":5000000,"txbytes":2000000,"uptime":3600,"mode":"11ax","security":"wpa3","ip6":["fd00::1","fd00::2"]},
 {"mac":"00:00:00:00:00:13","hostname":"laptop","name":"laptop","ip":"192.168.10.13","registered":true,"access":"permit","policy":"Policy0","priority":3,"schedule":"night","link":"up","port":"1","speed":1000,"interface":{"id":"Bridge0","description":"Home"},"traffic-shape":{"rx":5000,"tx":2000},"rxbytes":9000000000,"txbytes":1000000000,"uptime":7300},
 {"mac":"00:00:00:00:00:14","name":"nas","ip":"192.168.10.14","registered":true,"link":"down"},
 {"mac":"00:00:00:00:00:12","name":"tv","ip":"192.168.10.12","registered":true,"access":"deny","link":"down"}
]}`

const ifacesJSON = `{"WifiMaster0":{"id":"WifiMaster0","type":"WifiMaster","channel":6,"state":"up"},"WifiMaster1":{"id":"WifiMaster1","type":"WifiMaster","channel":36,"state":"up"}}`

func clients(t *testing.T) []Client {
	t.Helper()
	cl := ParseClients([]byte(hotspotJSON))
	AnnotateBands(cl, []byte(ifacesJSON))
	if len(cl) != 4 {
		t.Fatalf("клиентов %d", len(cl))
	}
	return cl
}

func byMAC(cl []Client, mac string) Client {
	for _, c := range cl {
		if c.MAC == mac {
			return c
		}
	}
	return Client{}
}

func TestPrivateMAC(t *testing.T) {
	for mac, want := range map[string]bool{"02:00:00:00:00:11": true, "00:00:00:00:00:13": false, "da:a1:19:00:00:00": true, "dc:a1:19:00:00:00": false, "": false, "zz:00": false} {
		if got := PrivateMAC(mac); got != want {
			t.Errorf("%q: %v", mac, got)
		}
	}
}

func TestParseClientExtended(t *testing.T) {
	cl := clients(t)
	p := byMAC(cl, "02:00:00:00:00:11")
	if !p.Private || p.Known || p.Band != "5 ГГц" || p.SSID != "TestNet" || p.IPv6 != 2 || p.RxBytes != 5e6 || p.TxBytes != 2e6 || p.SegID != "Bridge0" {
		t.Fatalf("%+v", p)
	}
	l := byMAC(cl, "00:00:00:00:00:13")
	if !l.Known || l.Policy != "Policy0" || l.Priority != 3 || l.Schedule != "night" || l.LimitRx != 5000 || l.LimitTx != 2000 || l.Port != "1" {
		t.Fatalf("%+v", l)
	}
}

func TestClientSections(t *testing.T) {
	cl := clients(t)
	want := map[string]string{"02:00:00:00:00:11": SecUnreg, "00:00:00:00:00:13": SecReg, "00:00:00:00:00:14": SecReg, "00:00:00:00:00:12": SecBlocked}
	for mac, sec := range want {
		if got := SectionOf(byMAC(cl, mac)); got != sec {
			t.Errorf("%s: %s", mac, got)
		}
	}
}

func TestClientListCounterAndFilter(t *testing.T) {
	cl := clients(t)
	titles := map[string]string{"Policy0": "Гости"}
	lp := ClientList(cl, SecReg, true, 0, 6, titles)
	if lp.Online != 1 || lp.Total != 2 || len(lp.Idx) != 1 || !strings.Contains(lp.Text, "В сети: <b>1/2</b>") {
		t.Fatalf("%+v\n%s", lp, lp.Text)
	}
	for _, w := range []string{"laptop", "192.168.10.13", "порт 1", "↓", "↑", "Гости"} {
		if !strings.Contains(lp.Text, w) {
			t.Errorf("строка клиента: нет %q в %s", w, lp.Text)
		}
	}
	if strings.Contains(lp.Text, "nas") {
		t.Error("не в сети показан при фильтре")
	}
	all := ClientList(cl, SecReg, false, 0, 6, titles)
	if len(all.Idx) != 2 || !strings.Contains(all.Text, "nas") {
		t.Fatalf("без фильтра: %s", all.Text)
	}
	// пагинация
	pg := ClientList(cl, SecReg, false, 1, 1, titles)
	if pg.Pages != 2 || pg.Page != 1 || len(pg.Idx) != 1 {
		t.Fatalf("%+v", pg)
	}
	// страница вне диапазона → первая
	if bad := ClientList(cl, SecReg, false, 99, 1, titles); bad.Page != 0 {
		t.Fatalf("%+v", bad)
	}
	un := ClientList(cl, SecUnreg, true, 0, 6, nil)
	if !strings.Contains(un.Text, "🕶") || !strings.Contains(un.Text, "5 ГГц") {
		t.Fatalf("%s", un.Text)
	}
	bl := ClientList(cl, SecBlocked, false, 0, 6, nil)
	if !strings.Contains(bl.Text, "tv") || !strings.Contains(bl.Text, "Без доступа в интернет") {
		t.Fatalf("%s", bl.Text)
	}
}

func TestClientCardFields(t *testing.T) {
	cl := clients(t)
	c := ClientCardX(byMAC(cl, "02:00:00:00:00:11"), nil, "")
	for _, w := range []string{"Имя устройства", "Wi-Fi 5 ГГц · TestNet", "02:00:00:00:00:11", "Приватный MAC", "192.168.10.11", "IPv6: 2", "В сети", "1ч 0м", "Отправлено клиентом", "Принято клиентом", "не зарегистрирован", "Политика доступа"} {
		if !strings.Contains(c, w) {
			t.Errorf("карточка: нет %q\n%s", w, c)
		}
	}
	// «Отправлено клиентом» = txbytes (2 МБ), «Принято клиентом» = rxbytes (5 МБ)
	if i, j := strings.Index(c, "Отправлено клиентом"), strings.Index(c, "Принято клиентом"); !(strings.Contains(c[i:j], "1,9 МБ") && strings.Contains(c[j:], "4,8 МБ")) {
		t.Errorf("направление трафика: %s", c)
	}
	l := ClientCardX(byMAC(cl, "00:00:00:00:00:13"), map[string]string{"Policy0": "Гости"}, "")
	for _, w := range []string{"По проводу · порт 1", "Гости", "3 Высокий", "night", "Ограничение скорости", "зарегистрирован"} {
		if !strings.Contains(l, w) {
			t.Errorf("карточка зарегистрированного: нет %q\n%s", w, l)
		}
	}
}

func TestClientNoticeAndUPnP(t *testing.T) {
	cl := clients(t)
	n := ClientNotice(byMAC(cl, "02:00:00:00:00:11"))
	for _, w := range []string{"Новое устройство", "phone-x", "Wi-Fi 5 ГГц · TestNet", "Приватный MAC", "192.168.10.11", "Не зарегистрирован"} {
		if !strings.Contains(n, w) {
			t.Errorf("уведомление: нет %q\n%s", w, n)
		}
	}
	raw := `{"redirect":[{"protocol":"tcp","port":5000,"destination":"192.168.10.13:5000","description":"app"},{"protocol":"udp","port":6000,"destination":"192.168.10.99:6000"}]}`
	l := ClientUPnP([]byte(raw), "192.168.10.13")
	if len(l) != 1 || !strings.Contains(l[0], "TCP 5000") || !strings.Contains(l[0], "app") {
		t.Fatalf("%v", l)
	}
	if got := ClientUPnP([]byte(`{}`), "192.168.10.13"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	if got := ClientUPnP([]byte(`мусор`), "192.168.10.13"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestPriorityName(t *testing.T) {
	if PriorityName(0) != "6 Нормальный (по умолчанию)" || PriorityName(1) != "1 Наивысший" {
		t.Fatal(PriorityName(0), PriorityName(1))
	}
}

func TestClientsHostileJSON(t *testing.T) {
	for _, raw := range []string{``, `null`, `[]`, `{"host":null}`, `{"host":[1,"x",null,{"mac":5,"interface":7,"traffic-shape":"x","ip6":3,"priority":"abc"}]}`} {
		cl := ParseClients([]byte(raw))
		_ = ClientList(cl, SecReg, true, 3, 6, nil)
		for _, c := range cl {
			_ = ClientCardX(c, nil, "")
			_ = ClientNotice(c)
		}
	}
}
