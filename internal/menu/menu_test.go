package menu

import (
	"slices"
	"testing"
)

func TestRenamedAndRulesHierarchy(t *testing.T) {
	if Entware != "🧩 Дополнительно" {
		t.Fatalf("Entware = %q", Entware)
	}
	if Resolve("🧩 Entware и rtk") != Entware {
		t.Fatalf("old alias did not resolve to %q", Entware)
	}
	wantRules := []string{Filters, Firewall, PortFwd, Routing, Domain, WifiACL}
	if !slices.Equal(Children[Rules], wantRules) {
		t.Fatalf("Rules children = %v, want %v", Children[Rules], wantRules)
	}
	if Parent(Remote) != Domain {
		t.Fatalf("Parent(Remote) = %q, want %q", Parent(Remote), Domain)
	}
	wantBC := Rules + " › " + Domain + " › " + Remote
	if got := Breadcrumb(Remote); got != wantBC {
		t.Fatalf("Breadcrumb(Remote) = %q, want %q", got, wantBC)
	}
}
