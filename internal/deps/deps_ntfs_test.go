package deps

import "testing"

// mkntfs — из ntfs-3g-utils (проверено по Packages aarch64-k3.10 и mipselsf-k3.4).
func TestBinPkgNTFS(t *testing.T) {
	if BinPkg["mkntfs"] != "ntfs-3g-utils" || BinPkg["mkfs.ntfs"] != "ntfs-3g-utils" {
		t.Fatal(BinPkg["mkntfs"])
	}
}
