package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchdogHelpers(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pid")
	if pid, rest := readPidFile(p); pid != 0 || rest != nil {
		t.Fatal("нет файла")
	}
	os.WriteFile(p, []byte("123\n/opt/bin/rtk\n-c\n/opt/etc/rtk/rtk.conf\ndaemon\n"), 0o644)
	pid, rest := readPidFile(p)
	if pid != 123 || len(rest) != 4 || rest[3] != "daemon" {
		t.Fatalf("%d %v", pid, rest)
	}
	if procMatches(0, "daemon") || procMatches(1, "daemon") || procMatches(os.Getpid(), "daemon") {
		t.Fatal("тестовый процесс не rtk daemon")
	}
	// демон ни разу не регистрировался — сторожу нечего запускать, паники нет
	daemonPidFile = filepath.Join(d, "none")
	var starts []time.Time
	if got := watchdogStep(0, &starts); got != 0 || len(starts) != 0 {
		t.Fatal(got)
	}
}
