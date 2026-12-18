package rlog

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPickLogPath(t *testing.T) {
	if got := PickLogPath("/nonexistent/usb"); got != DefaultPath {
		t.Fatalf("expected DefaultPath %q, got %q", DefaultPath, got)
	}
	usb := t.TempDir()
	old := MountsFile
	MountsFile = filepath.Join(t.TempDir(), "mounts")
	defer func() { MountsFile = old }()
	_ = os.WriteFile(MountsFile, []byte("/dev/sda1 "+usb+" ext4 rw 0 0\n"), 0o644)
	got := PickLogPath(usb)
	want := filepath.Join(usb, "rtk-logs", "rtk.log")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPersistEvent(t *testing.T) {
	old := eventsDst
	eventsDst = filepath.Join(t.TempDir(), "rtk-events.log")
	t.Cleanup(func() { eventsDst = old })

	PersistEvent("старт демона %s", "v0.1.22-dev")
	b, err := os.ReadFile(eventsDst)
	if err != nil || !strings.Contains(string(b), "старт демона v0.1.22-dev") {
		t.Fatalf("events: %q err=%v", b, err)
	}
}

func TestIsMountPointPlainDir(t *testing.T) {
	d := t.TempDir()
	sub := filepath.Join(d, "DATA")
	_ = os.Mkdir(sub, 0o755)
	old := MountsFile
	MountsFile = filepath.Join(d, "mounts")
	defer func() { MountsFile = old }()
	_ = os.WriteFile(MountsFile, []byte("ubi0:data /opt ubifs rw 0 0\n"), 0o644)
	if IsMountPoint(sub) {
		t.Fatal("plain folder must not be a mount point")
	}
	if got := PickLogPath(sub); got != DefaultPath {
		t.Fatalf("PickLogPath on plain dir = %q", got)
	}
	_ = os.WriteFile(MountsFile, []byte("/dev/sda1 "+sub+" ext4 rw 0 0\n"), 0o644)
	if !IsMountPoint(sub) {
		t.Fatal("listed in mounts must be mount point")
	}
	if IsMountPoint(filepath.Join(d, "missing")) {
		t.Fatal("missing path")
	}
}

func TestShortErr(t *testing.T) {
	in := "502 Bad Gateway: <html><head><style>x{}</style><title>502</title></head>\n<body><h1>Bad   gateway</h1></body></html>"
	got := ShortErr(in)
	if strings.Contains(got, "<") || strings.Contains(got, "\n") || strings.Contains(got, "x{}") {
		t.Fatalf("html not stripped: %q", got)
	}
	long := strings.Repeat("a", 500)
	if r := []rune(ShortErr(long)); len(r) != 161 {
		t.Fatalf("not truncated: %d", len(r))
	}
}

func TestRepeatCollapse(t *testing.T) {
	var out []string
	repLogf = func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	defer func() { repLogf = log.Printf }()
	now := time.Unix(0, 0)
	repNowFun = func() time.Time { return now }
	defer func() { repNowFun = time.Now }()
	for i := 0; i < 5; i++ {
		Repeat("t", "fail A")
	}
	Repeat("t", "fail B")
	RepeatReset("t")
	want := []string{"fail A", "fail A (повторилось 4 раз)", "fail B"}
	if strings.Join(out, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", out)
	}
	out = nil
	Repeat("t", "x")
	now = now.Add(16 * time.Minute)
	Repeat("t", "x")
	if len(out) != 2 || !strings.Contains(out[1], "повторилось 1 раз за") {
		t.Fatalf("periodic summary: %q", out)
	}
}
