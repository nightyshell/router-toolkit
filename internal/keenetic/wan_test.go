package keenetic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const ifaceSample = `{
  "Bridge0": {"id":"Bridge0","type":"Bridge","address":"192.168.10.1","connected":"yes","link":"up","global":false},
  "WifiMaster1/WifiStation0": {
    "id":"WifiMaster1/WifiStation0","type":"WifiStation","interface-name":"Station5G",
    "address":"192.168.1.38","connected":"yes","link":"up","state":"up",
    "global":true,"defaultgw":true,"priority":700,"system-name":"apclix0"
  },
  "GigabitEthernet0": {"id":"GigabitEthernet0","type":"GigabitEthernet","connected":"no","link":"down","global":true,"priority":500}
}`

func wanServer(iface, internet, wans string) *httptest.Server {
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
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestDetectWANWifiStation(t *testing.T) {
	// Как у пользователя: интернет через WifiStation, eth не defaultgw.
	srv := wanServer(ifaceSample, `{"internet":true,"gateway-accessible":true}`, `{"wan":{"id":"WifiMaster1/WifiStation0"}}`)
	defer srv.Close()
	r := New()
	r.Base = srv.URL + "/rci"
	w, err := r.DetectWAN(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != "WifiMaster1/WifiStation0" || w.Address != "192.168.1.38" || w.Linux != "apclix0" || !w.DefaultGW {
		t.Fatalf("%+v", w)
	}
}

func TestDetectWANPrefersInternetStatus(t *testing.T) {
	iface := `{
	  "A": {"id":"A","address":"10.0.0.2","connected":"yes","link":"up","global":true,"defaultgw":true,"priority":700,"system-name":"eth0"},
	  "B": {"id":"B","address":"192.168.1.38","connected":"yes","link":"up","global":true,"priority":100,"system-name":"apclix0"}
	}`
	srv := wanServer(iface, `{"interface":"B","internet":true}`, "")
	defer srv.Close()
	r := New()
	r.Base = srv.URL + "/rci"
	w, err := r.DetectWAN(context.Background(), "")
	if err != nil || w.ID != "B" {
		t.Fatalf("err=%v w=%+v", err, w)
	}
	if !strings.Contains(w.Source, "show/internet/status") {
		t.Fatalf("source=%s", w.Source)
	}
}

func TestDetectWANOverrideAndNoEth3(t *testing.T) {
	srv := wanServer(`{"Bridge0":{"id":"Bridge0","address":"192.168.10.1","connected":"yes","link":"up"}}`, "", "")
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

func TestYesNo(t *testing.T) {
	var i ifaceJSON
	if err := json.Unmarshal([]byte(`{"global":"yes","defaultgw":true,"connected":"yes"}`), &i); err != nil {
		t.Fatal(err)
	}
	if !i.Global.Bool() || !i.DefaultGW.Bool() || !i.isConnected() {
		t.Fatalf("%+v", i)
	}
}
