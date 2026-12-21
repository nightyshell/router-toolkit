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

func TestZ2KPanelDiscovery(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt/etc/z2k"), 0o755) // z2k без панели
	os.MkdirAll(filepath.Join(root, "opt/bin"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/bin/z2k"), nil, 0o755)
	has := func() bool {
		for _, a := range InstalledCatalog(root, map[int]bool{}) {
			if a.ID == "z2k" {
				return true
			}
		}
		return false
	}
	if has() {
		t.Fatal("без веб-панели z2k в удалённом доступе быть не должно")
	}
	os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	os.WriteFile(filepath.Join(root, "opt/etc/init.d/S96z2k-webpanel"), nil, 0o755)
	if !has() {
		t.Fatal("веб-панель установлена — должна быть в списке")
	}
	old := z2kPanelFile
	z2kPanelFile = filepath.Join(root, "port")
	defer func() { z2kPanelFile = old }()
	os.WriteFile(z2kPanelFile, []byte("9091\n"), 0o644)
	a, _ := Get("z2k")
	if a.ActualPort() != 9091 || a.Name != "Веб-панель z2k" {
		t.Fatal(a.ActualPort(), a.Name)
	}
}

func TestZ2KPanelBindHost(t *testing.T) {
	d := t.TempDir()
	old := z2kPanelFile
	z2kPanelFile = filepath.Join(d, "port")
	defer func() { z2kPanelFile = old }()
	a, _ := Get("z2k")
	if a.BindHost() != "" {
		t.Fatal("нет файла bind — пусто")
	}
	os.WriteFile(filepath.Join(d, "bind"), []byte("10.9.8.7\n"), 0o644)
	if a.BindHost() != "10.9.8.7" {
		t.Fatal(a.BindHost())
	}
	if r, _ := Get("router"); r.BindHost() != "" {
		t.Fatal("у веб-интерфейса роутера bind не задаётся")
	}
}
