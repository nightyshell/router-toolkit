package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStatusAndAppSizes(t *testing.T) {
	status := `Package: z2k
Version: 1.0
Status: install user installed
Installed-Size: 204800

Package: curl
Version: 8.5
Status: install user installed
Installed-Size: 102400

Package: removed-pkg
Version: 0.1
Status: deinstall ok config-files
Installed-Size: 50000
`
	pkgs := ParseStatus([]byte(status))
	if len(pkgs) != 2 {
		t.Fatalf("pkgs=%d", len(pkgs))
	}
	root := t.TempDir()
	// Create synthetic files for z2k and curl
	zdir := filepath.Join(root, "opt/zapret2")
	os.MkdirAll(zdir, 0o755)
	os.WriteFile(filepath.Join(zdir, "bin"), make([]byte, 4096), 0o644)
	infoDir := filepath.Join(root, "opt/lib/opkg/info")
	os.MkdirAll(infoDir, 0o755)
	curlBin := filepath.Join(root, "opt/bin/curl")
	os.MkdirAll(filepath.Dir(curlBin), 0o755)
	os.WriteFile(curlBin, make([]byte, 2048), 0o644)
	os.WriteFile(filepath.Join(infoDir, "curl.list"), []byte(curlBin+"\n"), 0o644)

	apps := AppSizes(root, pkgs)
	foundZ2k := false
	for _, a := range apps {
		if a.Spec.ID == "z2k" {
			foundZ2k = true
			if !a.Installed || a.Size != 4096 {
				t.Fatalf("z2k: %+v", a)
			}
		}
	}
	if !foundZ2k {
		t.Fatal("z2k not in ExtraApps")
	}

	deps := DependencySizes(root, pkgs, []string{"curl", "missing"})
	if len(deps) != 1 || deps[0].Name != "curl" || deps[0].Size != 2048 {
		t.Fatalf("deps: %+v", deps)
	}
}

func TestLowSpaceAndOptUsage(t *testing.T) {
	u, ok := OptUsage([]Mount{{Dev: "/dev/mtdblock9", Dir: "/opt", FS: "ubifs", Total: 100 << 20, Avail: 5 << 20, Free: 5 << 20}})
	if !ok || !LowSpace(u) {
		t.Fatalf("low space expected: %+v ok=%v", u, ok)
	}
	u2 := FSUsage{Total: 100 << 20, Avail: 40 << 20}
	if LowSpace(u2) {
		t.Fatalf("should not be low: %+v", u2)
	}
}
