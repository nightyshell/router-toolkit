package ipcheck

import (
	"net/netip"
	"testing"
)

func TestIsPublic(t *testing.T) {
	cases := map[string]bool{
		"10.1.2.3": false, "100.72.0.1": false, "192.168.1.1": false,
		"172.20.0.1": false, "8.8.8.8": true, "95.31.0.1": true,
	}
	for s, want := range cases {
		if got := IsPublic(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: got %v want %v", s, got, want)
		}
	}
}
