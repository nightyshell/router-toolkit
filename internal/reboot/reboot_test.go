package reboot

import (
	"strings"
	"testing"
)

func TestParseTime(t *testing.T) {
	ok := []struct {
		in   string
		h, m int
	}{
		{"03:30", 3, 30},
		{"3:05", 3, 5},
		{"00:00", 0, 0},
		{"23:59", 23, 59},
		{"3.30", 3, 30},
		{"0330", 3, 30},
		{"4 15", 4, 15},
	}
	for _, c := range ok {
		h, m, err := ParseTime(c.in)
		if err != nil || h != c.h || m != c.m {
			t.Errorf("ParseTime(%q) = %d:%d, %v", c.in, h, m, err)
		}
	}
	for _, bad := range []string{"", "24:00", "12:60", "-1:00", "abc", "99"} {
		if _, _, err := ParseTime(bad); err == nil {
			t.Errorf("ParseTime(%q) accepted", bad)
		}
	}
}

func TestParseDays(t *testing.T) {
	ok := map[string]string{
		"каждый день":   "*",
		"*":             "*",
		"будни":         "1,2,3,4,5",
		"выходные":      "0,6",
		"пн,ср,пт":      "1,3,5",
		"вс, сб":        "0,6",
		"7, 1":          "0,1",
		"1,2,3,4,5,6,7": "*",
		"mon wed fri":   "1,3,5",
	}
	for in, want := range ok {
		got, err := ParseDays(in)
		if err != nil || got != want {
			t.Errorf("ParseDays(%q) = %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"8", "foo", "пн,9"} {
		if _, err := ParseDays(bad); err == nil {
			t.Errorf("ParseDays(%q) accepted", bad)
		}
	}
}

func TestSetDisableEnableDeleteCommands(t *testing.T) {
	cmds, err := SetCommands(Plan{Hour: 4, Min: 30, Days: "1,3,5"}, false)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmds, " | ")
	want := "schedule rebootrouter | action start 30 4 1,3,5 | action stop 31 4 1,3,5 | exit | system reboot schedule rebootrouter | system configuration save"
	if joined != want {
		t.Fatalf("new:\n got  %s\n want %s", joined, want)
	}

	// Edit existing: removes old first
	cmds, err = SetCommands(Plan{Hour: 23, Min: 59, Days: "*"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if cmds[0] != "no system reboot schedule" || cmds[1] != "no schedule rebootrouter" {
		t.Fatalf("edit prefix: %v", cmds)
	}
	if !strings.Contains(strings.Join(cmds, "\n"), "action stop 0 0 *") {
		t.Fatalf("midnight rollover: %v", cmds)
	}

	if _, err := SetCommands(Plan{Hour: 25, Min: 0, Days: "*"}, false); err == nil {
		t.Fatal("bad hour accepted")
	}
	if _, err := SetCommands(Plan{Hour: 3, Min: 0, Days: "1; reboot"}, false); err == nil {
		t.Fatal("injection accepted")
	}

	if strings.Join(DisableCommands(), "|") != "no system reboot schedule|system configuration save" {
		t.Fatalf("disable: %v", DisableCommands())
	}
	if strings.Join(EnableCommands(), "|") != "system reboot schedule rebootrouter|system configuration save" {
		t.Fatalf("enable: %v", EnableCommands())
	}
	if strings.Join(DeleteCommands(), "|") != "no system reboot schedule|no schedule rebootrouter|system configuration save" {
		t.Fatalf("delete: %v", DeleteCommands())
	}
}

func TestParseConfigAndSummary(t *testing.T) {
	// Empty
	st := ParseConfig(nil, "")
	if st.Exists || st.Attached || !strings.Contains(st.Summary(), "не настроена") {
		t.Fatalf("empty: %+v %s", st, st.Summary())
	}

	// From JSON + running config (attached)
	j := []byte(`{"rebootrouter":{"action":[{"action":"start","min":30,"hour":3,"dow":"1,2,3,4,5"},{"action":"stop","min":31,"hour":3,"dow":"1,2,3,4,5"}]}}`)
	run := "!\nschedule rebootrouter\n    action start 30 3 1,2,3,4,5\n    action stop 31 3 1,2,3,4,5\n!\nsystem reboot schedule rebootrouter\n"
	st = ParseConfig(j, run)
	if !st.Exists || !st.Attached || !st.AttachOK || st.Plan.TimeText() != "03:30" || st.Plan.Days != "1,2,3,4,5" {
		t.Fatalf("active: %+v", st)
	}
	if !strings.Contains(st.Summary(), "03:30") || !strings.Contains(st.Summary(), "будням") {
		t.Fatalf("summary: %s", st.Summary())
	}

	// Disabled (exists in schedule, not attached in running-config)
	runOff := "!\nschedule rebootrouter\n    action start 15 5 *\n!\n"
	st = ParseConfig(nil, runOff)
	if !st.Exists || st.Attached || !st.AttachOK || st.Plan.TimeText() != "05:15" {
		t.Fatalf("disabled: %+v", st)
	}
	if !strings.Contains(st.Summary(), "выключена") {
		t.Fatalf("summary: %s", st.Summary())
	}
}
