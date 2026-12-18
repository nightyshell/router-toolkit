package memlimit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSelectTiers(t *testing.T) {
	if tr := Select(128); tr.Name != "128MB" || tr.MemLimit != 14<<20 || tr.GOGC != 30 || tr.LogMaxBytes != 64<<10 {
		t.Fatalf("128MB: %+v", tr)
	}
	if tr := Select(256); tr.Name != "256MB" || tr.MemLimit != 24<<20 || tr.GOGC != 50 || tr.LogMaxBytes != 128<<10 {
		t.Fatalf("256MB: %+v", tr)
	}
	if tr := Select(512); tr.Name != "512MB+" || tr.MemLimit != 40<<20 || tr.GOGC != 75 || tr.LogMaxBytes != 256<<10 {
		t.Fatalf("512MB: %+v", tr)
	}
	if tr := Select(0); tr.Name != "256MB" {
		t.Fatalf("unknown RAM should default to 256MB: %+v", tr)
	}
}

func TestTotalRAMMiB(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(p, []byte("MemTotal:         262144 kB\nMemFree:           65536 kB\n"), 0o644)
	if got := TotalRAMMiB(p); got != 256 {
		t.Fatalf("got %d, want 256", got)
	}
}

func TestWatchdogProcs(t *testing.T) {
	if WatchdogProcs("mipsle", 249) != 2 || WatchdogProcs("mipsle", 512) != 0 || WatchdogProcs("arm64", 128) != 0 || WatchdogProcs("mips", 0) != 0 {
		t.Fatal("WatchdogProcs")
	}
}
