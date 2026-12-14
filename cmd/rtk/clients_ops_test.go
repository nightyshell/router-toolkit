//go:build !no_tgbot

package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

const tmac = "02:00:00:00:00:11"

func cmdsOf(t *testing.T, ci clientInfo, act, arg string) string {
	t.Helper()
	c, err := clientCommands(ci, act, arg)
	if err != nil {
		t.Fatalf("%s %q: %v", act, arg, err)
	}
	var l []string
	for _, x := range c {
		l = append(l, x.Cmd)
	}
	return strings.Join(l, " ; ")
}

func TestClientCommands(t *testing.T) {
	reg := clientInfo{MAC: tmac, Known: true, Name: "phone", Bridge: "Bridge0", Masters5: []string{"WifiMaster1"}}
	unreg := reg
	unreg.Known = false
	hs := "ip hotspot host " + tmac + " "
	cases := []struct {
		ci       clientInfo
		act, arg string
		want     string
	}{
		{unreg, "register", "Телефон Пети", `known host "Телефон Пети" ` + tmac},
		{reg, "unregister", "", "no known host " + tmac},
		{reg, "wake", "", "ip hotspot wake " + tmac},
		{reg, "policy", "Policy0", hs + "permit ; " + hs + "policy Policy0"},
		{reg, "policy", "deny", hs + "deny"},
		{reg, "policy", "", "no " + hs + "policy ; " + hs + "permit"},
		{unreg, "policy", "Policy0", `known host phone ` + tmac + " ; " + hs + "permit ; " + hs + "policy Policy0"}, // авторегистрация
		{reg, "schedule", "night", hs + "schedule night"},
		{reg, "schedule", "", "no " + hs + "schedule"},
		{reg, "priority", "3", hs + "priority 3"},
		{reg, "priority", "6", "no " + hs + "priority"},
		{reg, "limit", "5000", "ip traffic-shape host " + tmac + " rate 5000"},
		{reg, "limit", "10000/2000", "ip traffic-shape host " + tmac + " rate 10000 asymmetric 2000"},
		{reg, "limit", "off", "no ip traffic-shape host " + tmac},
		{unreg, "ip", "192.168.10.50", "ip dhcp host phone " + tmac + " 192.168.10.50"}, // регистрация не нужна
		{clientInfo{MAC: tmac, DHCPName: "fixed"}, "ip", "off", "no ip dhcp host fixed"},
		{reg, "band", "2.4", "interface Bridge0 mac band " + tmac + " 0"},
		{reg, "band", "5", "interface Bridge0 mac band " + tmac + " 1"},
		{reg, "band", "both", "interface Bridge0 no mac band " + tmac},
		{reg, "vht", "on", "interface WifiMaster1 mac vht40 " + tmac},
		{reg, "vht", "off", "interface WifiMaster1 no mac vht40 " + tmac},
	}
	for _, c := range cases {
		if got := cmdsOf(t, c.ci, c.act, c.arg); got != c.want {
			t.Errorf("%s %q:\n got  %s\n want %s", c.act, c.arg, got, c.want)
		}
	}
}

func TestClientCommandsRejectBadInput(t *testing.T) {
	reg := clientInfo{MAC: tmac, Known: true, Bridge: "Bridge0", Masters5: []string{"WifiMaster1"}, Policies: []string{"Policy0"}, Scheds: []string{"night"}}
	bad := []struct{ act, arg string }{
		{"policy", "Policy0; reboot"}, {"policy", "Nope"}, {"schedule", "x y"}, {"schedule", "other"},
		{"priority", "0"}, {"priority", "8"}, {"priority", "abc"}, {"limit", "10"}, {"limit", "5000/10"}, {"limit", "x"},
		{"ip", "999.1.1.1"}, {"ip", "fe80::1"}, {"ip", "1.2.3.4; reboot"}, {"ip", "off"}, {"band", "6"},
		{"register", ""}, {"register", `";`}, {"nonsense", ""},
	}
	for _, c := range bad {
		if _, err := clientCommands(reg, c.act, c.arg); err == nil {
			t.Errorf("%s %q принято", c.act, c.arg)
		}
	}
	if _, err := clientCommands(clientInfo{MAC: "02:00:00:00:00:11; reboot"}, "wake", ""); err == nil {
		t.Error("MAC с командой принят")
	}
	if _, err := clientCommands(clientInfo{MAC: tmac, Known: true}, "band", "5"); err == nil {
		t.Error("диапазон без Bridge принят")
	}
	if _, err := clientCommands(clientInfo{MAC: tmac, Known: true}, "vht", "on"); err == nil {
		t.Error("VHT без радиомодуля 5 ГГц принят")
	}
	// имя регистрации не может внести вторую команду
	c, err := clientCommands(clientInfo{MAC: tmac}, "register", "x\"; reboot; \"")
	if err != nil || strings.Contains(c[0].Cmd, ";") {
		t.Errorf("%v %v", c, err)
	}
}

func TestParseRate(t *testing.T) {
	for in, want := range map[string][2]int{"5": {5000, 0}, "5 Мбит/с": {5000, 0}, "2,5 мбит": {2500, 0}, "512 Кбит/с": {512, 0}, "512к": {512, 0}, "10/2": {10000, 2000}, "10 Мбит/с / 512 кбит/с": {10000, 512}} {
		d, u, err := parseRate(in)
		if err != nil || d != want[0] || u != want[1] {
			t.Errorf("%q: %d %d %v", in, d, u, err)
		}
	}
	for _, in := range []string{"", "abc", "0", "-5", "10 кбит", "2000000", "5/x"} {
		if _, _, err := parseRate(in); err == nil {
			t.Errorf("%q принято", in)
		}
	}
}

// ---- clientSet на подменённых ndmc и RCI ----

type fakeRouter struct {
	mu      sync.Mutex
	cmds    []string
	failOn  string
	failOut string
	rci     map[string]string
}

func (r *fakeRouter) install(t *testing.T) {
	oldN, oldR := ndmcRun, rciRaw
	ndmcRun = func(_ context.Context, cmd string) (string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.cmds = append(r.cmds, cmd)
		if r.failOn != "" && strings.Contains(cmd, r.failOn) {
			return r.failOut, errors.New("exit status 1")
		}
		return "", nil
	}
	rciRaw = func(path string) ([]byte, error) {
		if v, ok := r.rci[path]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("нет узла " + path)
	}
	t.Cleanup(func() { ndmcRun, rciRaw = oldN, oldR })
}

const hsJSON = `{"host":[{"mac":"02:00:00:00:00:11","hostname":"phone","ip":"192.168.10.11","registered":false,"link":"up","interface":{"id":"Bridge0","description":"Home"},"ap":"WifiMaster1/AccessPoint0"}]}`
const ifJSON = `{"WifiMaster0":{"id":"WifiMaster0","type":"WifiMaster","channel":6},"WifiMaster1":{"id":"WifiMaster1","type":"WifiMaster","channel":36}}`

func newRouter() *fakeRouter {
	return &fakeRouter{rci: map[string]string{
		"show/ip/hotspot": hsJSON, "show/interface": ifJSON,
		"ip/policy": `{"Policy0":{"description":"Гости"}}`, "schedule": `{"night":{}}`,
	}}
}

func TestClientSetAutoRegistersAndSaves(t *testing.T) {
	r := newRouter()
	r.install(t)
	note, err := clientSet(context.Background(), tmac, "policy", "Policy0")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"known host phone " + tmac, "ip hotspot host " + tmac + " permit", "ip hotspot host " + tmac + " policy Policy0", "system configuration save"}
	if strings.Join(r.cmds, "|") != strings.Join(want, "|") {
		t.Fatalf("команды: %q", r.cmds)
	}
	if !strings.Contains(note, "автоматически зарегистрирован") {
		t.Errorf("note=%q", note)
	}
	// неизвестная политика не доходит до роутера
	r.cmds = nil
	if _, err := clientSet(context.Background(), tmac, "policy", "Policy9"); err == nil || len(r.cmds) != 0 {
		t.Fatalf("err=%v cmds=%v", err, r.cmds)
	}
	// лимит: текст пользователя переводится в кбит/с
	r.cmds = nil
	if _, err := clientSet(context.Background(), tmac, "limit", "5 Мбит/с"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.cmds, "|"), "rate 5000") {
		t.Fatalf("%q", r.cmds)
	}
	// диапазон 5 ГГц и VHT используют Bridge и радиомодуль 5 ГГц из данных роутера
	r.cmds = nil
	_, _ = clientSet(context.Background(), tmac, "band", "5")
	_, _ = clientSet(context.Background(), tmac, "vht", "on")
	j := strings.Join(r.cmds, "|")
	if !strings.Contains(j, "interface Bridge0 mac band "+tmac+" 1") || !strings.Contains(j, "interface WifiMaster1 mac vht40 "+tmac) {
		t.Fatalf("%q", r.cmds)
	}
}

func TestClientSetRouterRejects(t *testing.T) {
	r := newRouter()
	r.failOn, r.failOut = "policy Policy0", "Command::Base error[7274499]: argument parse error."
	r.install(t)
	_, err := clientSet(context.Background(), tmac, "policy", "Policy0")
	if err == nil || !strings.Contains(err.Error(), "argument parse error") || !strings.Contains(err.Error(), "роутер отклонил") {
		t.Fatalf("err=%v", err)
	}
	for _, c := range r.cmds {
		if c == "system configuration save" {
			t.Fatal("конфигурация сохранена после отказа")
		}
	}
	// текст ошибки в выводе при нулевом коде возврата — тоже отказ
	r2 := newRouter()
	r2.install(t)
	ndmcRun = func(context.Context, string) (string, error) { return "Error: unknown host", nil }
	if _, err := clientSet(context.Background(), tmac, "wake", ""); err == nil {
		t.Fatal("ошибка в выводе не замечена")
	}
}

func TestClientSetWakeDoesNotSave(t *testing.T) {
	r := newRouter()
	r.install(t)
	if _, err := clientSet(context.Background(), tmac, "wake", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.cmds, "|") != "ip hotspot wake "+tmac {
		t.Fatalf("%q", r.cmds)
	}
}

func TestDeviceOpCommands(t *testing.T) {
	r := newRouter()
	r.install(t)
	if err := deviceOp(context.Background(), tmac, "deny", ""); err != nil {
		t.Fatal(err)
	}
	want := "known host phone " + tmac + "|ip hotspot host " + tmac + " deny|system configuration save"
	if strings.Join(r.cmds, "|") != want {
		t.Fatalf("%q", r.cmds)
	}
}

// ---- чтение настроек ----

func TestClientOpts(t *testing.T) {
	r := newRouter()
	r.rci["interface/Bridge0/mac/band"] = `{"` + tmac + `":"1"}`
	r.rci["interface/WifiMaster1/mac/vht40"] = `["` + tmac + `"]`
	r.rci["ip/dhcp/host"] = `{"fixed":{"mac":"` + tmac + `","ip":"192.168.10.50"}}`
	r.rci["show/upnp/redirect"] = `{"redirect":[{"protocol":"tcp","port":80,"destination":"192.168.10.11:80"}]}`
	r.install(t)
	o, err := clientOpts(context.Background(), tmac)
	if err != nil {
		t.Fatal(err)
	}
	if o.Band != "5" || !o.VHT || !o.VHTKnown || o.StaticIP != "192.168.10.50" || !o.StaticKnown || len(o.UPnP) != 1 || o.CurrentIP != "192.168.10.11" {
		t.Fatalf("%+v", o)
	}
	if len(o.Policies) != 1 || o.Policies[0].Title != "Гости" || len(o.Schedules) != 1 {
		t.Fatalf("%+v", o)
	}
	// узлы недоступны → «не прочитано», без паники
	r2 := &fakeRouter{rci: map[string]string{"show/ip/hotspot": hsJSON}}
	r2.install(t)
	o, err = clientOpts(context.Background(), tmac)
	if err != nil || o.Band != "" || o.VHTKnown || o.StaticKnown || o.UPnPKnown || len(o.Notes) == 0 {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := clientOpts(context.Background(), "bad"); err == nil {
		t.Fatal("плохой MAC принят")
	}
}

func TestReadersTolerateHostileJSON(t *testing.T) {
	for _, raw := range []string{``, `null`, `[]`, `{}`, `"x"`, `[1,2]`, `{"a":1}`, `{"a":{"mac":5}}`, `[{"mac":[]}]`} {
		_ = namedOptions([]byte(raw))
		_, _ = mentionsMAC([]byte(raw), tmac)
		_, _ = bandOf([]byte(raw), tmac)
		_, _ = findDHCPHost([]byte(raw), tmac)
	}
	if b, ok := bandOf([]byte(`{}`), tmac); !ok || b != "both" {
		t.Errorf("пустой список диапазонов: %q %v", b, ok)
	}
	if b, ok := bandOf([]byte(`[{"mac":"`+tmac+`","band":0}]`), tmac); !ok || b != "2.4" {
		t.Errorf("%q %v", b, ok)
	}
	if _, ok := bandOf([]byte(`не json`), tmac); ok {
		t.Error("мусор разобран")
	}
}
