package netrules

import (
	"strings"
	"testing"
)

func TestAddDDNSCmds(t *testing.T) {
	c, err := AddDDNSCmds(DDNSNew{Name: "home", Type: "noip", Domain: "home.example.com", Username: "u@example.com", Password: "p4ss"}, "GigabitEthernet1")
	if err != nil {
		t.Fatal(err)
	}
	want := "dyndns profile home|type noip|domain home.example.com|username u@example.com|password p4ss|exit|interface GigabitEthernet1|dyndns profile home|exit|system configuration save"
	if strings.Join(c, "|") != want {
		t.Fatalf("got %s", strings.Join(c, "|"))
	}
	c, _ = AddDDNSCmds(DDNSNew{Name: "x", Type: "custom", Domain: "x.example.com", Password: "p", URL: "https://u.example.com/u"}, "")
	if strings.Join(c, "|") != "dyndns profile x|type custom|domain x.example.com|password p|url https://u.example.com/u|exit|system configuration save" {
		t.Fatalf("custom: %v", c)
	}
	for _, bad := range []DDNSNew{
		{Name: "a", Type: "bogus", Domain: "a.example.com", Password: "p"},
		{Name: "a", Type: "noip", Domain: "nodot", Password: "p"},
		{Name: "a", Type: "noip", Domain: "a.example.com", Password: "has space"},
		{Name: "a", Type: "noip", Domain: "a.example.com", Password: "p\nsystem reboot"},
		{Name: "_WEBADMIN", Type: "noip", Domain: "a.example.com", Password: "p"},
		{Name: "a", Type: "custom", Domain: "a.example.com", Password: "p", URL: "ftp://x"},
	} {
		if _, err := AddDDNSCmds(bad, ""); err == nil {
			t.Errorf("ожидалась ошибка для %+v", bad)
		}
	}
}

func TestBindUpdateDeleteDDNS(t *testing.T) {
	on, _ := BindDDNSCmds("home", "ISP", true)
	off, _ := BindDDNSCmds("home", "ISP", false)
	if strings.Join(on, "|") != "interface ISP|dyndns profile home|exit|system configuration save" ||
		strings.Join(off, "|") != "interface ISP|no dyndns profile|exit|system configuration save" {
		t.Fatalf("%v %v", on, off)
	}
	if _, err := BindDDNSCmds("home", "", true); err == nil {
		t.Fatal("без интерфейса нельзя")
	}
	up, _ := UpdateDDNSCmds("ISP", false)
	if strings.Join(up, "|") != "interface ISP|dyndns update|exit" {
		t.Fatal(up)
	}
	del, _ := DeleteDDNSCmds("home", []string{"ISP"})
	if strings.Join(del, "|") != "interface ISP|no dyndns profile|exit|no dyndns profile home|system configuration save" {
		t.Fatal(del)
	}
}

func TestApplyDDNSBindings(t *testing.T) {
	cfg := "dyndns profile home\n    type noip\n    domain home.example.com\n    password SECRET\n!\ndyndns profile spare\n    type duckdns\n!\ninterface ISP\n    description WAN\n    dyndns profile home\n!\n"
	l := ApplyDDNSBindings(ParseDDNS(cfg), cfg)
	if len(l) != 2 || !l[0].Enabled || l[0].Interfaces[0] != "ISP" || l[1].Enabled {
		t.Fatalf("%+v", l)
	}
	if DDNSProfileName("My.Home.example.com") != "my_home_example_com" {
		t.Fatal(DDNSProfileName("My.Home.example.com"))
	}
}
