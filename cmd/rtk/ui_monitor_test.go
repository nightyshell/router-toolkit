package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/render"
)

func TestMonitorCards(t *testing.T) {
	fx := func(n string) []byte {
		b, err := os.ReadFile("../../internal/render/testdata/keenos-5.1.10/" + n + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	stat := 1000.0
	old := rciRaw
	t.Cleanup(func() { rciRaw = old })
	rciRaw = func(p string) ([]byte, error) {
		switch {
		case p == "show/system":
			return fx("show_system"), nil
		case p == "show/interface":
			return fx("show_interface"), nil
		case p == "show/ip/hotspot":
			return fx("show_ip_hotspot"), nil
		case p == "show/internet/status":
			return []byte(`{"internet":true}`), nil
		case p == "show/version":
			return []byte(`{"release":"5.1.10"}`), nil
		case strings.HasPrefix(p, "show/interface/stat?name=WifiMaster1%2FWifiStation0"):
			stat += 3000
			return []byte(`{"rxbytes":` + strconv.FormatFloat(stat, 'f', 0, 64) + `,"txbytes":10}`), nil
		}
		return nil, errors.New("нет")
	}
	ctx := context.Background()
	s, _, err := monitorCard(ctx, nil, "sys", "", 0)
	if err != nil || !strings.Contains(s, "Системный монитор") || !strings.Contains(s, "Upstream") || !strings.Contains(s, "KeeneticOS 5.1.10") {
		t.Fatal(err, s)
	}
	if !strings.Contains(s, "↓ ") { // скорость по двум замерам show/interface/stat
		t.Fatalf("нет скорости:\n%s", s)
	}
	// трафик: свежий прошлый замер — без паузы
	monMu.Lock()
	monHosts, monHostsAt = render.ParseHostsT(fx("show_ip_hotspot")), time.Now().Add(-5*time.Second)
	monMu.Unlock()
	start := time.Now()
	s, _, err = monitorCard(ctx, nil, "traf", "s", 5)
	if err != nil || !strings.Contains(s, "Скорость") || time.Since(start) > 2*time.Second {
		t.Fatal(err, s, time.Since(start))
	}
	s, _, err = monitorCard(ctx, nil, "traf", "v", 5)
	if err != nil || !strings.Contains(s, "Объём") || !strings.Contains(s, "LAPTOP-1") {
		t.Fatal(err, s)
	}
	s, _, err = monitorCard(ctx, nil, "wifi", "", 8)
	if err != nil || !strings.Contains(s, "5 ГГц") || !strings.Contains(s, "канал <b>52") {
		t.Fatal(err, s)
	}
}
