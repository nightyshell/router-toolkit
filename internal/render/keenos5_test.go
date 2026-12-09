package render

import (
	"os"
	"strings"
	"testing"
)

// Реальные ответы RCI KeenOS 5.1.10 (WBR3000UAX), обезличенные: testdata/keenos-5.1.10.
func fixture(t *testing.T, n string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/keenos-5.1.10/" + n + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestKeenOS5Processes(t *testing.T) {
	ps := ParseProcesses(fixture(t, "show_processes"))
	if len(ps) != 4 { // служба NDM с "pid": -1 — не процесс
		t.Fatalf("процессов %d: %+v", len(ps), ps)
	}
	if ps[0].Comm != "cloudflared" || ps[0].RSSMB < 30 || ps[0].State != "S" {
		t.Fatalf("сортировка/память/состояние: %+v", ps[0])
	}
	out := Processes(fixture(t, "show_processes"), false)
	if strings.Contains(out, "S…") || !strings.Contains(out, "rtk") {
		t.Fatal(out)
	}
}

func TestKeenOS5ClientsDedup(t *testing.T) {
	cl := ParseClients(fixture(t, "show_ip_hotspot"))
	if len(cl) != 1 {
		t.Fatalf("одно устройство с двумя IP должно быть одной записью: %+v", cl)
	}
	c := cl[0]
	if c.Name != "LAPTOP-1" || c.IP != "192.168.10.77" || len(c.IPs) != 2 || c.Port != "1" || c.Wifi {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(ClientCard(c), "порт 1") {
		t.Fatal(ClientCard(c))
	}
}

func TestClientName(t *testing.T) {
	for _, tc := range [][3]string{
		{"LAPTOP-1 - Home network - 2026-12-02 10:10", "LAPTOP-1", "LAPTOP-1"},
		{"Телевизор", "android-1", "Телевизор"},
		{"phone - Home network - 2026-12-02 10:10", "", "phone"},
		{"", "host", "host"},
	} {
		if g := clientName(tc[0], tc[1]); g != tc[2] {
			t.Errorf("clientName(%q,%q)=%q, want %q", tc[0], tc[1], g, tc[2])
		}
	}
}

func TestKeenOS5NAT(t *testing.T) {
	out := NAT(fixture(t, "show_ip_nat"))
	if !strings.Contains(out, "Соединения через NAT: 3") || !strings.Contains(out, "192.168.10.77:") {
		t.Fatal(out)
	}
}

func TestKeenOS5Wans(t *testing.T) {
	out := Wans(fixture(t, "show_wans"))
	for _, w := range []string{"80 МГц", "1201 Мбит/с", "WPA2", "192.168.1.38"} {
		if !strings.Contains(out, w) {
			t.Fatalf("нет %q: %s", w, out)
		}
	}
}

func TestKeenOS5System(t *testing.T) {
	out := System(fixture(t, "show_system"))
	if !strings.Contains(out, "из 512 МБ") || !strings.Contains(out, "1д 1ч") {
		t.Fatal(out)
	}
}

func TestKeenOS5Ifaces(t *testing.T) {
	raw := fixture(t, "show_interface")
	out := Ifaces(raw)
	if !strings.Contains(out, "HomeNet") {
		t.Fatal(out)
	}
	card := IfaceCard(raw, "WifiMaster0/AccessPoint0")
	if !strings.Contains(card, "Имя в CLI: <b>AccessPoint</b>") || strings.Contains(card, "Linux") {
		t.Fatal(card)
	}
}
