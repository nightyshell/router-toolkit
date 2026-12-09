package render

import (
	"strings"
	"testing"
)

// Фикстуры синтетические: форма ответов RCI на железе не подтверждена (кроме show/wans и internet/status).

func TestWansDoubleString(t *testing.T) {
	// show/wans приходит JSON-строкой с JSON внутри; ut=15260 с → 4:14
	raw := []byte(`"{\"version\":1,\"wan\":{\"id\":\"WifiMaster0/WifiStation0\",\"ip\":\"192.168.1.5\",\"ut\":15260,\"wb\":80,\"wr\":1201,\"wm\":\"802.11ax\",\"we\":\"wpa2\"},\"wbk\":[]}"`)
	out := Wans(raw)
	for _, want := range []string{"WifiMaster0/WifiStation0", "192.168.1.5", "4:14", "802.11ax", "WPA2", "80 МГц", "1201 Мбит/с"} {
		if !strings.Contains(out, want) {
			t.Errorf("нет %q в\n%s", want, out)
		}
	}
}

func TestInternet(t *testing.T) {
	raw := []byte(`{"checked":5,"enabled":true,"gateway-accessible":true,"dns-accessible":false,"captive-accessible":true,"internet":true,"gateway":{"interface":"ISP","address":"10.0.0.1"}}`)
	out := Internet(raw)
	for _, want := range []string{"✅ Интернет работает", "❌ DNS", "10.0.0.1", "ISP"} {
		if !strings.Contains(out, want) {
			t.Errorf("нет %q в\n%s", want, out)
		}
	}
}

func TestSystem(t *testing.T) {
	raw := []byte(`{"cpuload":12,"memtotal":486000,"memfree":120000,"memcache":50000,"membuffers":10000,"swaptotal":0,"swapfree":0,"conn":"310/16384","uptime":"90061","hostname":"Keenetic"}`)
	s := ParseSystem(raw)
	if !s.HasMem || s.MemTotalMB != 475 || s.MemUsedMB != 357 || s.ConnUsed != 310 {
		t.Fatalf("%+v", s)
	}
	out := System(raw)
	for _, want := range []string{"12%", "357 из 475 МБ", "1д 1ч 1м", "310 из 16384"} {
		if !strings.Contains(out, want) {
			t.Errorf("нет %q в\n%s", want, out)
		}
	}
}

func TestVersion(t *testing.T) {
	raw := []byte(`{"release":"5.1.10","title":"5.1.10","arch":"aarch64","sandbox":"stable","hw_id":"CUDY","description":"Cudy WBR3000UAX","ndm":{"cdate":"01 Jan 2026"},"ndw":{"features":"wifi,usb,a,b,c,d,e,f,g,h","components":"a,b,c"}}`)
	out := Version(raw)
	for _, want := range []string{"Cudy WBR3000UAX", "5.1.10", "aarch64", "01 Jan 2026", "и ещё 2", "Компонентов установлено: <b>3"} {
		if !strings.Contains(out, want) {
			t.Errorf("нет %q в\n%s", want, out)
		}
	}
}

func TestProcessesTop15(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"process":[`)
	for i := 0; i < 72; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"pid":` + strings.Repeat("1", 1) + string(rune('0'+i%10)) + `,"comm":"p<&>` + string(rune('a'+i%26)) + `","vm-rss":` + string(rune('1'+i%9)) + `000,"cpu":` + string(rune('0'+i%3)) + `,"state":"S"}`)
	}
	sb.WriteString(`]}`)
	out := Processes([]byte(sb.String()), false)
	if strings.Count(out, "<code>") != 16 { // шапка + 15
		t.Errorf("строк таблицы: %d\n%s", strings.Count(out, "<code>"), out)
	}
	if !strings.Contains(out, "топ-15 из 72") || strings.Contains(out, "<&>") {
		t.Errorf("заголовок/экранирование:\n%s", out)
	}
	if all := Processes([]byte(sb.String()), true); strings.Count(all, "<code>") != 73 {
		t.Errorf("все: %d", strings.Count(all, "<code>"))
	}
}

func TestIfacesAndCard(t *testing.T) {
	raw := []byte(`{"ISP":{"id":"ISP","type":"GigabitEthernet","description":"Провайдер","state":"up","link":"up","address":"10.1.2.3","mac":"aa:bb"},"Bridge0":{"id":"Bridge0","type":"Bridge","state":"up","link":"up","address":"192.168.1.1"},"Wg0":{"id":"Wg0","type":"Wireguard","state":"down","link":"down"}}`)
	l := ParseIfaces(raw)
	if len(l) != 3 || l[2].ID != "Wg0" || l[2].Up {
		t.Fatalf("%+v", l)
	}
	if out := Ifaces(raw); !strings.Contains(out, "10.1.2.3") || !strings.Contains(out, "⚪️") {
		t.Error(out)
	}
	if c := IfaceCard(raw, "ISP"); !strings.Contains(c, "Провайдер") || !strings.Contains(c, "aa:bb") {
		t.Error(c)
	}
}

func TestClients(t *testing.T) {
	raw := []byte(`{"host":[{"mac":"AA:BB:CC:00:00:01","ip":"192.168.1.10","hostname":"phone","active":true,"ssid":"Home","rssi":-50,"access":"permit","registered":true},{"mac":"aa:bb:cc:00:00:02","ip":"192.168.1.11","name":"TV <1>","active":false,"access":"deny"},{"mac":"aa:bb:cc:00:00:03","ip":"192.168.1.12","active":"yes"}]}`)
	cl := ParseClients(raw)
	if len(cl) != 3 || Online(cl) != 2 || cl[1].MAC != "aa:bb:cc:00:00:01" || !cl[1].Wifi || cl[2].Online {
		t.Fatalf("%+v", cl)
	}
	out := Clients(raw)
	if !strings.Contains(out, "2 онлайн из 3") || !strings.Contains(out, "TV &lt;1&gt;") || !strings.Contains(out, "⛔️") {
		t.Error(out)
	}
}

func TestRoutes(t *testing.T) {
	raw := []byte(`{"route":[{"destination":"0.0.0.0","mask":"0.0.0.0","gateway":"10.0.0.1","interface":"ISP","metric":0},{"destination":"192.168.1.0","mask":"255.255.255.0","interface":"Bridge0"}]}`)
	out := Routes(raw)
	if !strings.Contains(out, "по умолчанию</code> → <code>10.0.0.1</code> через ISP") || !strings.Contains(out, "192.168.1.0/255.255.255.0") {
		t.Error(out)
	}
}

func TestUnknownShapeFallsBack(t *testing.T) {
	if out := NAT([]byte(`{"foo":"bar"}`)); out == "" {
		t.Error("пусто")
	}
	if out := System([]byte(`{"zzz":1}`)); !strings.Contains(out, "zzz") {
		t.Error(out)
	}
	if out := Version([]byte(`not json`)); out != "" {
		t.Error(out)
	}
}

func TestHTMLEscape(t *testing.T) {
	var d Doc
	d.KV("k<", "v&>")
	if d.String() != "k&lt;: <b>v&amp;&gt;</b>" {
		t.Error(d.String())
	}
}
