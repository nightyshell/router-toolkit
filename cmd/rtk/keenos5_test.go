//go:build !no_tgbot

package main

import (
	"os"
	"testing"
)

func TestParseKnownHostsKeenOS5(t *testing.T) {
	b, err := os.ReadFile("../../internal/render/testdata/keenos-5.1.10/known_host.json")
	if err != nil {
		t.Fatal(err)
	}
	m := parseKnownHosts(b)
	if n := m["02:00:00:00:00:01"]; len(n) != 1 || n[0] != "LAPTOP-1 - Home network - 2026-12-02 10:10" {
		t.Fatalf("%v", m)
	}
}

func TestWifiBand(t *testing.T) {
	for _, c := range []struct {
		m    string
		ch   float64
		want string
	}{{"WifiMaster0", 3, "2,4 ГГц"}, {"WifiMaster1", 52, "5 ГГц"}, {"WifiMaster1", 0, "5 ГГц"}, {"WifiMaster0", 36, "5 ГГц"}} {
		if g := wifiBand(c.m, c.ch); g != c.want {
			t.Errorf("%v → %s", c, g)
		}
	}
}

func TestQuoteArg(t *testing.T) {
	if quoteArg("a b") != `"a b"` || quoteArg("ab") != "ab" {
		t.Fatal()
	}
}
