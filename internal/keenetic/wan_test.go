package keenetic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Реальные ответы с Cudy WBR3000UAX, KeenOS 5.1.10 (2026-12-03).
const realInternetStatus = `{"checked":"2026-12-03T00:00:00","enabled":false,"reliable":true,"gateway-accessible":true,"dns-accessible":true,"captive-accessible":true,"internet":true,"gateway":{"interface":"WifiMaster1/WifiStation0","address":"192.168.1.1","failures":0,"accessible":true,"excluded":true}}`

// show/wans на этом железе приходит JSON-строкой (двойной Unmarshal).
const realWansInner = `{"version":1,"wan":{"id":"WifiMaster1/WifiStation0","ut":"15260","ip":"192.168.1.38","wb":"80","wr":"1201","wm":"802.11ax","we":"wpa2"},"wbk":[]}`

const ifaceDownISPUpStation = `{
  "Bridge0": {"id":"Bridge0","type":"Bridge","address":"192.168.10.1","connected":"yes","link":"up","global":false},
  "GigabitEthernet0/Vlan2": {
    "id":"GigabitEthernet0/Vlan2","type":"Vlan","interface-name":"ISP",
    "address":"","connected":"no","link":"down","state":"down",
    "global":true,"defaultgw":true,"priority":700,"system-name":"eth2.2"
  },
  "WifiMaster1/WifiStation0": {
    "id":"WifiMaster1/WifiStation0","type":"WifiStation","interface-name":"Station5G",
    "address":"192.168.1.38","connected":"yes","link":"up","state":"up",
    "global":true,"defaultgw":false,"priority":100
  }
}`

func encodeWansAsString() string {
	b, _ := json.Marshal(realWansInner)
	return string(b)
}

func wanServer(iface, internet, wans, routes string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rci/show/interface":
			w.Write([]byte(iface))
		case "/rci/show/internet/status":
			if internet == "" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(internet))
		case "/rci/show/wans":
			if wans == "" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(wans))
		case "/rci/show/ip/route":
			if routes == "" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(routes))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestParseInternetStatusGatewayInterface(t *testing.T) {
	id, src := parseInternetStatusIF([]byte(realInternetStatus))
	if id != "WifiMaster1/WifiStation0" || src != "show/internet/status.gateway.interface" {
		t.Fatalf("id=%q src=%q", id, src)
	}
}

func TestParseWansDoubleEncoded(t *testing.T) {
	id, ip := parseWans([]byte(encodeWansAsString()))
	if id != "WifiMaster1/WifiStation0" || ip != "192.168.1.38" {
		t.Fatalf("id=%q ip=%q (двойной JSON)", id, ip)
	}
	id, ip = parseWans([]byte(realWansInner))
	if id != "WifiMaster1/WifiStation0" || ip != "192.168.1.38" {
		t.Fatalf("id=%q ip=%q (обычный объект)", id, ip)
	}
}

func TestParseDefaultRoute(t *testing.T) {
	wrapped := `{"route":[{"destination":"0.0.0.0/0","gateway":"192.168.1.1","interface":"WifiMaster1/WifiStation0","metric":0,"flags":"UG","rejecting":false}]}`
	if g := parseDefaultRouteIF([]byte(wrapped)); g != "WifiMaster1/WifiStation0" {
		t.Fatalf("wrapped: %q", g)
	}
	arr := `[{"destination":"10.0.0.0/8","interface":"Bridge0","metric":0},{"destination":"0.0.0.0","mask":"0.0.0.0","interface":"PPPoE0","metric":0}]`
	if g := parseDefaultRouteIF([]byte(arr)); g != "PPPoE0" {
		t.Fatalf("array: %q", g)
	}
}

func TestDetectWANPrefersLiveWifiStationOverDownISP(t *testing.T) {
	// Как на железе: ISP Vlan2 down без адреса, но defaultgw+priority=700;
	// живой WAN — WifiStation 192.168.1.38. Источники — реальные JSON.
	srv := wanServer(ifaceDownISPUpStation, realInternetStatus, encodeWansAsString(),
		`{"route":[{"destination":"0.0.0.0/0","interface":"WifiMaster1/WifiStation0","metric":0}]}`)
	defer srv.Close()
	r := New()
	r.Base = srv.URL + "/rci"
	d, err := r.ExplainWAN(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	w := d.Chosen
	if w.ID != "WifiMaster1/WifiStation0" || w.Address != "192.168.1.38" {
		t.Fatalf("выбран %+v, debug:\n%s", w, d.DebugString())
	}
	if w.Linux == "eth2.2" || w.Linux == "eth3" {
		t.Fatalf("подставлен Linux ISP/eth: %q", w.Linux)
	}
	if !strings.Contains(w.Source, "gateway.interface") {
		t.Fatalf("источник должен быть internet/status: %s", w.Source)
	}
}

func TestDetectWANRankingWithoutHints(t *testing.T) {
	// Даже без internet/status и show/wans down-ISP с defaultgw не должен победить.
	srv := wanServer(ifaceDownISPUpStation, "", "", "")
	defer srv.Close()
	r := New()
	r.Base = srv.URL + "/rci"
	w, err := r.DetectWAN(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != "WifiMaster1/WifiStation0" || w.Address != "192.168.1.38" {
		t.Fatalf("ранжирование выбрало %+v", w)
	}
}

func TestDownISPNeverBeatsLive(t *testing.T) {
	down := WAN{ID: "GigabitEthernet0/Vlan2", Link: "down", Connected: false, DefaultGW: true, Global: true, Priority: 700}
	up := WAN{ID: "WifiMaster1/WifiStation0", Link: "up", Connected: true, Address: "192.168.1.38", Priority: 100}
	sd, _ := ScoreWAN(down, "")
	su, _ := ScoreWAN(up, "WifiMaster1/WifiStation0")
	if su <= sd {
		t.Fatalf("живой %d должен быть выше down-ISP %d", su, sd)
	}
}

func TestDetectWANOverrideAndNoEth3(t *testing.T) {
	srv := wanServer(`{"Bridge0":{"id":"Bridge0","address":"192.168.10.1","connected":"yes","link":"up"}}`, "", "", "")
	defer srv.Close()
	r := New()
	r.Base = srv.URL + "/rci"
	if _, err := r.DetectWAN(context.Background(), ""); err == nil {
		t.Fatal("ожидалась ошибка, а не fallback на eth3")
	}
	if _, err := r.DetectWAN(context.Background(), "eth3"); err == nil {
		t.Fatal("несуществующий eth3 не должен выбираться")
	}
}

func TestLinuxMissingIsQuestionMark(t *testing.T) {
	w := WAN{ID: "WifiMaster1/WifiStation0", Address: "192.168.1.38", Type: "WifiStation", Link: "up", Connected: true}
	s := w.String()
	if !strings.Contains(s, "Linux: ?") {
		t.Fatalf("ожидался Linux: ?, получено:\n%s", s)
	}
	if strings.Contains(s, "eth") {
		t.Fatalf("нельзя подставлять eth: %s", s)
	}
}

func TestYesNo(t *testing.T) {
	var i ifaceJSON
	if err := json.Unmarshal([]byte(`{"global":"yes","defaultgw":true,"connected":"yes"}`), &i); err != nil {
		t.Fatal(err)
	}
	if !i.Global.Bool() || !i.DefaultGW.Bool() || !i.isConnected() {
		t.Fatalf("%+v", i)
	}
}

func TestUnwrapJSON(t *testing.T) {
	inner := `{"wan":{"id":"X"}}`
	enc, _ := json.Marshal(inner)
	if string(unwrapJSON(enc)) != inner {
		t.Fatalf("got %s", unwrapJSON(enc))
	}
}
