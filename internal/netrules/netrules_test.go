package netrules

import (
	"strings"
	"testing"
)

// Все тестовые фикстуры — синтетические (RFC 5737 / RFC 3849 / example.com / aa:bb:cc:dd:ee:01).
const sampleCfg = `
known host "Test Phone" aa:bb:cc:dd:ee:01
known host "Test Laptop" aa:bb:cc:dd:ee:02
!
ip name-server 192.0.2.53 example.com on ISP
ipv6 name-server 2001:db8::53
!
dns-proxy
    transit
    tls upstream 198.51.100.1 sni dns.example.com spki ABC123 domain corp.example.com interface ISP
    https upstream https://dns.example.com/dns-query spki DEF456
!
dns-proxy profile Work
    name-server 203.0.113.53
!
access-list _WEBADMIN_ISP
    permit tcp any eq 443 host 192.0.2.10 eq 8443 schedule workdays description "HTTPS inbound"
    deny udp 198.51.100.0 255.255.255.0 any range 1000 2000 disabled description "Block test"
!
ipv6 access-list _WEBADMIN_ISP6
    permit tcp any host 2001:db8::10 eq 22 description "SSH v6"
!
interface ISP
    ip access-group _WEBADMIN_ISP in
    ipv6 access-group _WEBADMIN_ISP6 in
!
ip static tcp ISP 8080 192.0.2.20 80 schedule workdays description "Web test"
ipv6 static udp ISP thru 9000 9010 2001:db8::20 description "UDP range"
!
object-group fqdn bypass-list
    include example.com
    include sub.example.org
    include 192.0.2.10
    include 198.51.100.0/24
    include 2001:db8::/32
!
ip route 203.0.113.0 255.255.255.0 192.0.2.1 ISP auto ! Test route
ipv6 route 2001:db8:1::/48 2001:db8::1 ISP
dns-proxy route bypass-list Wireguard0 auto exclusive
!
dyndns profile main
    service custom
    domain router.example.com
    username testuser
    password SUPER_SECRET_PASSWORD_123
    url https://user:TOPSECRET@ddns.example.com/update?token=SECRET999
    auto-detect
    interface ISP
!
interface WifiMaster0/AccessPoint0
    description "Основной"
    mac access-list type white
    mac access-list address aa:bb:cc:dd:ee:01
!
interface WifiMaster0/AccessPoint1
    description "Гости"
    mac access-list type black
    mac access-list address aa:bb:cc:dd:ee:02
!
`

func TestParseAndCmdsDNS(t *testing.T) {
	profs := ParseDNSProfiles(sampleCfg)
	if len(profs) != 2 {
		t.Fatalf("expected 2 profiles, got %d", len(profs))
	}
	if !profs[0].Transit || len(profs[0].Servers) != 4 {
		t.Fatalf("sys profile = %+v", profs[0])
	}
	if profs[1].Name != "Work" || len(profs[1].Servers) != 1 {
		t.Fatalf("custom profile = %+v", profs[1])
	}
	cmds, err := AddDNSServerCmds("Системный", DNSServer{Type: DNSDOT, Address: "192.0.2.53", TLSDomain: "dns.example.com"})
	if err != nil || !strings.Contains(cmds[0], "dns-proxy tls upstream 192.0.2.53 sni dns.example.com") {
		t.Fatalf("AddDNSServerCmds = %v, %v", cmds, err)
	}
	if _, err := AddDNSServerCmds("Системный", DNSServer{Type: DNSDOH, Address: "http://insecure.example.com"}); err == nil {
		t.Fatal("expected error for non-https DoH URL")
	}
}

func TestParseAndCmdsFirewall(t *testing.T) {
	rules := ParseFirewall(sampleCfg)
	if len(rules) != 3 {
		t.Fatalf("expected 3 rules, got %d", len(rules))
	}
	if rules[0].Interface != "ISP" || rules[0].Direction != "in" || !rules[0].Enabled || rules[0].Description != "HTTPS inbound" {
		t.Fatalf("rule[0] = %+v", rules[0])
	}
	if rules[1].Enabled || rules[1].DstPort != "1000-2000" {
		t.Fatalf("rule[1] = %+v", rules[1])
	}
	if !rules[2].IPv6 || rules[2].Interface != "ISP" {
		t.Fatalf("rule[2] = %+v", rules[2])
	}
	cmds, err := AddFWRuleCmds(FWRule{ACL: "_WEBADMIN_ISP", Action: "permit", Proto: "tcp", Src: "any", Dst: "any", DstPort: "80-81"})
	if err != nil || !strings.Contains(cmds[1], "range 80 81") {
		t.Fatalf("AddFWRuleCmds = %v, %v", cmds, err)
	}
}

func TestParseAndCmdsPortFwdAndUPnP(t *testing.T) {
	rules := ParsePortFwd(sampleCfg)
	if len(rules) != 2 {
		t.Fatalf("expected 2 portfwd rules, got %d", len(rules))
	}
	if rules[0].Proto != "tcp" || rules[0].OpenPort != "8080" || rules[0].Target != "192.0.2.20" || rules[0].ToPort != "80" {
		t.Fatalf("pf[0] = %+v", rules[0])
	}
	if !rules[1].IPv6 || rules[1].OpenPort != "9000-9010" {
		t.Fatalf("pf[1] = %+v", rules[1])
	}
	upnp := ParseUPnP([]byte(`[{"protocol":"TCP","external-port":51413,"internal-ip":"192.0.2.30","internal-port":51413,"description":"BitTorrent"}]`))
	if len(upnp) != 1 || upnp[0].ExtPort != 51413 {
		t.Fatalf("upnp = %+v", upnp)
	}
	cmds, err := AddPortFwdCmds(PortFwdRule{InIface: "ISP", Proto: "tcp", OpenPort: "8000-8005", Target: "192.0.2.20"})
	if err != nil || !strings.Contains(cmds[0], "thru 8000 8005") {
		t.Fatalf("AddPortFwdCmds = %v, %v", cmds, err)
	}
}

func TestParseAndCmdsRoutingAndDNSRoutes(t *testing.T) {
	routes, lists, dnsR := ParseRouting(sampleCfg)
	if len(routes) != 2 || len(lists) != 1 || len(dnsR) != 1 {
		t.Fatalf("routes=%d lists=%d dnsR=%d", len(routes), len(lists), len(dnsR))
	}
	if lists[0].DomainCount != 2 || lists[0].IPv4Count != 2 || lists[0].IPv6Count != 1 {
		t.Fatalf("list counts = %+v", lists[0])
	}
	if !dnsR[0].Auto || !dnsR[0].Exclusive || dnsR[0].Interface != "Wireguard0" {
		t.Fatalf("dnsR[0] = %+v", dnsR[0])
	}
	cmds, err := AddDomainEntryCmds("bypass-list", "test.example.com")
	if err != nil || cmds[1] != "include test.example.com" {
		t.Fatalf("AddDomainEntryCmds = %v, %v", cmds, err)
	}
}

func TestParseDDNSScrubsPasswords(t *testing.T) {
	ddns := ParseDDNS(sampleCfg)
	if len(ddns) != 1 {
		t.Fatalf("expected 1 ddns, got %d", len(ddns))
	}
	d := ddns[0]
	if d.Domain != "router.example.com" || d.Username != "testuser" || !d.AutoDetect || len(d.Interfaces) != 1 {
		t.Fatalf("ddns = %+v", d)
	}
	if strings.Contains(d.CustomURL, "TOPSECRET") || strings.Contains(d.CustomURL, "SECRET999") {
		t.Fatalf("secret leaked into CustomURL: %q", d.CustomURL)
	}
}

func TestParseAndCmdsWifiACL(t *testing.T) {
	segs := ParseWifiACL(sampleCfg)
	if len(segs) != 2 {
		t.Fatalf("expected 2 wifi segments, got %d", len(segs))
	}
	if segs[0].Mode != ACLWhite || len(segs[0].Entries) != 1 || segs[0].Entries[0].Name != "Test Phone" {
		t.Fatalf("seg[0] = %+v", segs[0])
	}
	if segs[1].Mode != ACLBlack || segs[1].Entries[0].Name != "Test Laptop" {
		t.Fatalf("seg[1] = %+v", segs[1])
	}
	cmds, err := WifiACLMACCmds("WifiMaster0/AccessPoint0", "AA:BB:CC:DD:EE:03", true)
	if err != nil || cmds[1] != "mac access-list address aa:bb:cc:dd:ee:03" {
		t.Fatalf("WifiACLMACCmds = %v, %v", cmds, err)
	}
}

func TestKeenetic51RealShapes(t *testing.T) {
	// Синтетическая фикстура по реальной структуре KeeneticOS 5.1.10:
	// пустой dyndns profile _WEBADMIN, выключенные AccessPoint1..6, активный Bridge0.
	cfg51 := `
dyndns profile _WEBADMIN
!
interface WifiMaster0/AccessPoint0
    rename AccessPoint
    description "Wi-Fi 2.4"
    mac access-list type none
    up
!
interface WifiMaster0/AccessPoint1
    mac access-list type none
    down
!
interface Bridge0
    rename Home
    description "Home network"
    mac access-list type white
    mac access-list address aa:bb:cc:dd:ee:01
!
`
	if got := ParseDDNS(cfg51); len(got) != 0 {
		t.Fatalf("empty _WEBADMIN stub must be ignored, got %+v", got)
	}
	merged := MergeDDNSStatus(ParseDDNS(sampleCfg), []byte(`[{"profile":"main","status":"updated","type":"custom"}]`))
	if len(merged) != 1 || merged[0].Status != "updated" {
		t.Fatalf("MergeDDNSStatus = %+v", merged)
	}
	segs := ParseWifiACL(cfg51)
	if len(segs) != 2 {
		t.Fatalf("expected 2 active segments (AccessPoint0 + Bridge0, skipping down AccessPoint1), got %+v", segs)
	}
	r6 := ParseIPv6Routes([]byte(`{"route6":[{"destination":"2001:db8::/64","gateway":"::","interface":"Bridge0","metric":256,"flags":"U"}]}`))
	if len(r6) != 1 || r6[0].Destination != "2001:db8::/64" || r6[0].Interface != "Bridge0" {
		t.Fatalf("ParseIPv6Routes = %+v", r6)
	}
}
