package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/rlog"
)

func TestMigrateLegacy(t *testing.T) {
	d := t.TempDir()
	oldRun, oldLogDir := filepath.Join(d, "run"), filepath.Join(d, "log")
	os.MkdirAll(oldRun, 0o755)
	os.MkdirAll(oldLogDir, 0o755)
	for _, n := range []string{"rtk-alive", "rtk-daemon.pid", "rtk-updating", "rtk-debug.json"} {
		os.WriteFile(filepath.Join(oldRun, n), []byte("x"), 0o600)
	}
	os.WriteFile(filepath.Join(oldRun, "dropbear.pid"), []byte("1"), 0o600) // чужой — не трогать
	os.WriteFile(filepath.Join(oldRun, "rtk-other"), []byte("1"), 0o600)    // не из списка — не трогать
	lg := filepath.Join(oldLogDir, "rtk.log")
	os.WriteFile(lg, []byte("a кнопка: x\nb rtk v1: старт демона\nc <html>ПАНИКА</html>\n"), 0o600)
	ev := filepath.Join(d, "events.log")
	rlog.SetEventsPathForTest(ev)
	defer rlog.SetEventsPathForTest(rlog.EventsPath)
	legacyRunDir, legacyLog = oldRun, lg
	defer func() { legacyRunDir, legacyLog = "/opt/var/run", "/opt/var/log/rtk.log" }()

	migrateLegacy()
	for _, n := range []string{"rtk-alive", "rtk-daemon.pid", "rtk-updating", "rtk-debug.json"} {
		if _, err := os.Stat(filepath.Join(oldRun, n)); err == nil {
			t.Fatalf("%s not removed", n)
		}
	}
	for _, n := range []string{"dropbear.pid", "rtk-other"} {
		if _, err := os.Stat(filepath.Join(oldRun, n)); err != nil {
			t.Fatalf("%s must stay", n)
		}
	}
	if _, err := os.Stat(lg); err == nil {
		t.Fatal("old log not removed")
	}
	b, _ := os.ReadFile(ev)
	s := string(b)
	if !strings.Contains(s, "старт демона") || !strings.Contains(s, "ПАНИКА") || strings.Contains(s, "кнопка") || strings.Contains(s, "<html>") || !strings.Contains(s, "миграция") {
		t.Fatalf("events: %s", s)
	}
	// повторный запуск — тишина
	os.Remove(ev)
	migrateLegacy()
	if _, err := os.Stat(ev); err == nil {
		t.Fatal("second run must be silent")
	}
}

func TestChildrenRSS(t *testing.T) {
	d := t.TempDir()
	mk := func(pid, ppid, rss string) {
		os.MkdirAll(filepath.Join(d, pid), 0o755)
		os.WriteFile(filepath.Join(d, pid, "status"), []byte("Name:\tx\nPPid:\t"+ppid+"\nVmRSS:\t"+rss+" kB\n"), 0o644)
	}
	mk("100", "1", "12000")  // rtk
	mk("200", "100", "3000") // ssh
	mk("300", "200", "500")  // внук
	mk("400", "1", "9999")   // чужой
	kb, n := childrenRSS(d, 100)
	if kb != 3500 || n != 2 {
		t.Fatalf("kb=%d n=%d", kb, n)
	}
}

func TestWatchdogDaemonEnv(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "30MiB")
	w := strings.Join(watchdogEnv(), "\n")
	if !strings.Contains(w, "GOMEMLIMIT=8MiB") || !strings.Contains(w, "RTK_DAEMON_GOMEMLIMIT=30MiB") || strings.Contains(w, "\nGOMEMLIMIT=30MiB") {
		t.Fatalf("watchdog env: %s", w)
	}
	t.Setenv("GOMEMLIMIT", "8MiB")
	t.Setenv("RTK_DAEMON_GOMEMLIMIT", "30MiB")
	dEnv := strings.Join(daemonEnv(), "\n")
	if !strings.Contains(dEnv, "GOMEMLIMIT=30MiB") || strings.Contains(dEnv, "8MiB") {
		t.Fatalf("daemon env: %s", dEnv)
	}
}

func TestMigrateLegacyPreservesUpdateLockAndTouchesOldReady(t *testing.T) {
	d := t.TempDir()
	oldRun := filepath.Join(d, "oldrun")
	newRun := filepath.Join(d, "newrun")
	os.MkdirAll(oldRun, 0o755)
	os.MkdirAll(newRun, 0o755)
	os.WriteFile(filepath.Join(oldRun, "rtk-updating"), []byte("from=v0.1.21-dev\nto=v0.1.25-dev\n"), 0o644)

	oldLegacyRun, oldLock, oldUpdFlag := legacyRunDir, updateLockPath, legacyUpgraded
	legacyRunDir = oldRun
	updateLockPath = filepath.Join(newRun, "rtk-updating")
	legacyUpgraded = false
	defer func() {
		legacyRunDir, updateLockPath, legacyUpgraded = oldLegacyRun, oldLock, oldUpdFlag
	}()

	migrateLegacy()
	if _, err := os.Stat(filepath.Join(oldRun, "rtk-updating")); !os.IsNotExist(err) {
		t.Fatal("old rtk-updating should be removed")
	}
	b, err := os.ReadFile(updateLockPath)
	if err != nil || !strings.Contains(string(b), "v0.1.25-dev") {
		t.Fatalf("migrated lock missing or corrupt: %q, %v", string(b), err)
	}
	if !legacyUpgraded {
		t.Fatal("expected legacyUpgraded=true")
	}
}
