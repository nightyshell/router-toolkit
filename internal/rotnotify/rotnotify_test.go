package rotnotify

import (
	"sync/atomic"
	"testing"
	"time"
)

func newT(t *testing.T, grace time.Duration) (*Tracker, *int32) {
	t.Helper()
	var n int32
	tr := New(30*time.Millisecond, grace, func() { atomic.AddInt32(&n, 1) })
	t.Cleanup(tr.Stop)
	return tr, &n
}

func wait() { time.Sleep(80 * time.Millisecond) }

func TestInitialStartupDoesNotNotify(t *testing.T) {
	tr, n := newT(t, time.Hour)
	tr.Observe(map[string]string{"a": ""})
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	tr.Observe(map[string]string{"a": "https://a1.example.com", "b": "https://b1.example.com"})
	wait()
	if *n != 0 {
		t.Fatalf("fired %d on startup", *n)
	}
}

func TestRotationFiresOnce(t *testing.T) {
	tr, n := newT(t, time.Hour)
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	if !tr.Observe(map[string]string{"a": "https://a2.example.com"}) {
		t.Fatal("rotation not detected")
	}
	wait()
	if *n != 1 {
		t.Fatalf("fired %d, want 1", *n)
	}
}

func TestCoalesceProviders(t *testing.T) {
	tr, n := newT(t, time.Hour)
	tr.Observe(map[string]string{"a": "https://a1.example.com", "b": "https://b1.example.com"})
	tr.Observe(map[string]string{"a": "https://a2.example.com", "b": "https://b1.example.com"})
	tr.Observe(map[string]string{"a": "https://a2.example.com", "b": ""})
	tr.Observe(map[string]string{"a": "https://a2.example.com", "b": "https://b2.example.com"})
	wait()
	if *n != 1 {
		t.Fatalf("fired %d, want 1", *n)
	}
}

func TestUnchangedOrReturnedSameNoNotify(t *testing.T) {
	tr, n := newT(t, time.Hour)
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	tr.Observe(map[string]string{"a": ""})
	tr.Observe(map[string]string{})
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	wait()
	if *n != 0 {
		t.Fatalf("fired %d, want 0", *n)
	}
}

func TestNewProviderAfterGraceNotifies(t *testing.T) {
	tr, n := newT(t, 0)
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	wait()
	if *n != 1 {
		t.Fatalf("fired %d, want 1", *n)
	}
}

func TestStopCancelsPending(t *testing.T) {
	tr, n := newT(t, time.Hour)
	tr.Observe(map[string]string{"a": "https://a1.example.com"})
	tr.Observe(map[string]string{"a": "https://a2.example.com"})
	tr.Stop()
	wait()
	if *n != 0 {
		t.Fatalf("fired %d after Stop", *n)
	}
}
