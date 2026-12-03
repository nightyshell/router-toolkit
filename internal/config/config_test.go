package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdatePreservesAndPerms(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etc", "rtk.conf")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("# комментарий\nbot.enabled = false\nbot.token =\nip.services = a,b\n"), 0o644)
	c, _ := Load(p)
	if err := c.Update(map[string]string{"bot.token": "123:AAA", "bot.enabled": "true", "router.id": "ab"}); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("права %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	for _, want := range []string{"# комментарий", "bot.enabled = true", "bot.token = 123:AAA", "ip.services = a,b", "router.id = ab"} {
		if !strings.Contains(s, want) {
			t.Fatalf("нет %q в:\n%s", want, s)
		}
	}
	if strings.Count(s, "bot.token") != 1 {
		t.Fatalf("дубликат ключа:\n%s", s)
	}
	c2, _ := Load(p)
	if c2.Str("bot.token", "") != "123:AAA" || !c2.Bool("bot.enabled", false) || !c.Has("router.id") {
		t.Fatal("значения не прочитались")
	}
	if err := c.Update(map[string]string{"x": "a\nb"}); err == nil {
		t.Fatal("перевод строки должен отклоняться")
	}
}

func TestUpdateCreatesNew(t *testing.T) {
	p := filepath.Join(t.TempDir(), "new", "rtk.conf")
	c, _ := Load(p)
	if err := c.Update(map[string]string{"a.b": "1"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, st)
	}
}
