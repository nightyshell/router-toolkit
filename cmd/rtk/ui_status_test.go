package main

import (
	"strings"
	"testing"
)

func TestRenderStatus(t *testing.T) {
	out := renderStatus(statusData{
		Name: "Дом <1>", NetKnown: true, NetOK: true, IPKnown: true, IPWhite: false, ExtIP: "1.2.3.4",
		ClientsKnown: true, Online: 5, Total: 12, MemKnown: true, MemPct: 61, MemUsed: 290, MemMB: 475,
		Flash: &flashInfo{FS: "ext4", Total: 30 << 30, Free: 12 << 30}, UptimeKnown: true, Uptime: 93784,
		Fw: "5.1.10", Model: "Cudy", Version: "0.1.6-dev",
	})
	for _, w := range []string{"Дом &lt;1&gt;", "✅ работает", "<b>серый</b>", "1.2.3.4", "<b>5</b>", "61%", "в порядке", "12.0 GiB", "1д 2ч 3м", "5.1.10", "rtk 0.1.6-dev"} {
		if !strings.Contains(out, w) {
			t.Errorf("нет %q в\n%s", w, out)
		}
	}
	bad := renderStatus(statusData{Version: "x", Flash: &flashInfo{ReadOnly: true, FS: "ext4"}})
	for _, w := range []string{"нет данных", "только чтение"} {
		if !strings.Contains(bad, w) {
			t.Errorf("нет %q в\n%s", w, bad)
		}
	}
	if !strings.Contains(renderStatus(statusData{NetKnown: true}), "❌ недоступен") {
		t.Error("интернет ❌")
	}
	if !strings.Contains(renderStatus(statusData{}), "не найдена") {
		t.Error("флешка не найдена")
	}
}
