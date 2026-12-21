package main

import (
	"strings"
	"testing"
)

func TestDebugHTMLCompact(t *testing.T) {
	st := debugState{Open: true, HostFP: "SHA256:abc", Addrs: []debugAddr{
		{Name: "https-pinggy", URL: "https://p.example.com/ws/tok"}, {Name: "https-cloudpub", URL: "https://c.example.com/ws/tok"},
		{Name: "pinggy", Host: "t.example.com", Port: 41000}},
		Pending: []string{"❌ bore.pub (TCP): <!DOCTYPE html> x — повторю позже"}}
	h := debugHTML(st)
	for _, w := range []string{"⚙️ Управление › 👤 Пользователи и доступ › 🛠 Доступ для отладки\n\n",
		"🛠 <b>Доступ для отладки открыт</b> — до закрытия вручную", "Ключ хоста: <code>SHA256:abc</code>",
		"✅ pinggy (HTTPS)\n", "✅ 🇷🇺 CloudPub (HTTPS)\n", "✅ pinggy (TCP)\n", "<blockquote expandable>", "<pre>", "curl -fsSLo /tmp/rtk",
		"debug connect https://c.example.com/ws/tok", "ssh -p 41000 root@t.example.com", "AGENTS.md", "❌ Не поднялись (повторяю): bore.pub (TCP)"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	head := h[:strings.Index(h, "<blockquote")]
	if strings.Contains(head, "ssh -o") || strings.Contains(h, "DOCTYPE") {
		t.Fatalf("команды — только в свёрнутом блоке, HTML ошибок нет:\n%s", h)
	}
	c := debugCopyCmd(st)
	if !strings.Contains(c, "c.example.com") || len([]rune(c)) > 256 {
		t.Fatalf("копируется команда CloudPub: %q", c)
	}
	b := debugButtonsFor(st)
	if b[0][0][1] != "copy:"+c || b[len(b)-1][1][1] != "nm:" {
		t.Fatalf("кнопки: %v", b)
	}
	long := debugState{Open: true, Addrs: []debugAddr{{Name: "https-x", URL: "https://" + strings.Repeat("a", 300) + "/ws/t"}}}
	if debugCopyCmd(long) != "" || debugButtonsFor(long)[0][0][1] == "copy:" {
		t.Fatal("команда длиннее 256 — без кнопки копирования")
	}
}

func TestDebugPublishGoesToWindowAndRestoreNotice(t *testing.T) {
	var shown, notes []string
	setDebugBot(func(chat int64, h string, b [][][2]string) { shown = append(shown, h) },
		func(k, r, s string) { notes = append(notes, k+"|"+r+"|"+s) })
	defer setDebugBot(nil, nil)
	debugPublishState(debugState{Open: true, Chat: 5, Addrs: []debugAddr{{Name: "pinggy", Host: "h", Port: 1}}}, "")
	debugPublishState(debugState{Chat: 5}, "⛔ закрыт <x>")
	if len(shown) != 2 || !strings.Contains(shown[0], "Доступ для отладки открыт") || !strings.Contains(shown[1], "⛔ закрыт &lt;x&gt;") {
		t.Fatalf("показ: %q", shown)
	}
	oldPath := debugStatePath
	debugStatePath = t.TempDir() + "/st.json"
	defer func() { debugStatePath = oldPath }()
	debugRestoredNotice(t.Context(), 5)
	if len(notes) != 1 || notes[0] != "dbg:restore|debug|🔄 Восстановлен доступ для отладки" {
		t.Fatalf("новость о восстановлении: %q", notes)
	}
}
