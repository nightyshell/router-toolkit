package apps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledCatalogFiltersAbsentApps(t *testing.T) {
	root := t.TempDir()
	// Ничего не установлено, порты не слушаются → только встроенный keenetic.
	got := InstalledCatalog(root, nil)
	if len(got) != 1 || got[0].ID != "keenetic" {
		t.Fatalf("expected only keenetic, got %v", got)
	}

	// Добавляем opkg-пакет magitrickle и бинарник firc + слушающий порт z2k (8088).
	_ = os.MkdirAll(filepath.Join(root, "opt/lib/opkg"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "opt/lib/opkg/status"), []byte("Package: magitrickle\nStatus: install user installed\n\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "opt/bin"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "opt/bin/firc"), []byte("x"), 0o755)

	got = InstalledCatalog(root, map[int]bool{8088: true})
	ids := map[string]bool{}
	for _, a := range got {
		ids[a.ID] = true
	}
	for _, want := range []string{"keenetic", "magitrickle", "firc", "z2k"} {
		if !ids[want] {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	if ids["awg-manager"] || ids["mihomo-ui"] {
		t.Fatalf("uninstalled apps leaked into catalog: %v", got)
	}
}
