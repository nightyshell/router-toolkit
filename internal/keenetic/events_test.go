package keenetic

import "testing"

func TestImportant(t *testing.T) {
	lines := []string{
		"Dec 9 07:00:00 I Core::Syslog: started",
		"Dec 9 07:01:00 E sda1: I/O error, dev sda, sector 123",
		"Dec 9 07:01:01 E sda1: I/O error, dev sda, sector 123",
		"Dec 9 07:02:00 W Network::Interface: link down on eth3",
		"Dec 9 07:03:00 I ntp: sync error",
		"Dec 9 07:04:00 I something boring",
	}
	got := Important(lines, 10)
	if len(got) != 2 || got[0] != lines[1] || got[1] != lines[3] {
		t.Fatalf("%q", got)
	}
	if got := Important(lines, 1); len(got) != 1 || got[0] != lines[3] {
		t.Fatalf("%q", got)
	}
}
