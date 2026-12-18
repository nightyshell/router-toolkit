package rlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickLogPath(t *testing.T) {
	if got := PickLogPath("/nonexistent/usb"); got != DefaultPath {
		t.Fatalf("expected DefaultPath %q, got %q", DefaultPath, got)
	}
	usb := t.TempDir()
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
