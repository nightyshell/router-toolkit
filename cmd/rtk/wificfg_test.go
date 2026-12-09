package main

import "testing"

// Образец — из публичного примера running-config Keenetic (archive.keenetic.ru, NDMS 2.06).
const sampleRunning = `! $$$ Model: ZyXEL Keenetic III
interface WifiMaster0
 country-code RU
 up
!
interface WifiMaster0/AccessPoint0
 rename AccessPoint
 authentication wpa-psk ns3 jKuPH5mnBz35SQ6V+reKQfMb
 encryption wpa2
 ssid Keenetic-5227
 up
!
interface WifiMaster1/AccessPoint0
 authentication wpa-psk plainPass123
 ssid "Home 5G"
 up
!
interface WifiMaster0/AccessPoint1
 ssid Guest
 down
!
`

func TestParseWifiConfig(t *testing.T) {
	m := parseWifiConfig(sampleRunning)
	if c := m["WifiMaster0/AccessPoint0"]; c.SSID != "Keenetic-5227" || c.Pass != "jKuPH5mnBz35SQ6V+reKQfMb" {
		t.Fatalf("%+v", c)
	}
	if c := m["WifiMaster1/AccessPoint0"]; c.SSID != "Home 5G" || c.Pass != "plainPass123" {
		t.Fatalf("%+v", c)
	}
	if c := m["WifiMaster0/AccessPoint1"]; c.SSID != "Guest" || c.Pass != "" {
		t.Fatalf("%+v", c)
	}
	if _, ok := m["WifiMaster0"]; ok {
		t.Fatal("лишний интерфейс")
	}
}
