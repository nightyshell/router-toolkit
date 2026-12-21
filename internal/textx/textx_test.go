package textx

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanLine(t *testing.T) {
	cases := map[string]string{
		"\ufeffд\r":                   "д",
		"  Да  ":                      "Да",
		"\x1b[A":                      "",
		"Туц\x7f\x7f\x7fNew router 1": "New router 1",
		"abc\bd":                      "abd",
		"a\u200bb":                    "ab",
		"\xffд":                       "д",
	}
	for in, want := range cases {
		if got := CleanLine(in); got != want {
			t.Errorf("CleanLine(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestTruncRunes(t *testing.T) {
	s := "доступ к Telegram по всем маршрутам"
	got := TruncRunes(s, 24)
	if !utf8.ValidString(got) || Runes(got) > 24 || !strings.HasSuffix(got, "…") {
		t.Fatalf("%q", got)
	}
	if TruncRunes("abc", 24) != "abc" {
		t.Fatal()
	}
}

func TestTruncBytesValid(t *testing.T) {
	s := strings.Repeat("я", 10) // 20 байт
	got := TruncBytes(s, 5, "…")
	if !utf8.ValidString(got) {
		t.Fatalf("%q", got)
	}
}

func TestPaginate(t *testing.T) {
	var lines []string
	for i := 0; i < 250; i++ {
		lines = append(lines, "строка журнала номер "+strings.Repeat("x", i%7))
	}
	pages := Paginate(strings.Join(lines, "\n"), 800, 40)
	if len(pages) < 5 {
		t.Fatalf("мало страниц: %d", len(pages))
	}
	var joined []string
	for _, p := range pages {
		if Runes(p) > 800 || strings.Count(p, "\n")+1 > 40 || !utf8.ValidString(p) {
			t.Fatalf("страница вне лимита: рун=%d", Runes(p))
		}
		joined = append(joined, p)
	}
	if strings.Join(joined, "\n") != strings.Join(lines, "\n") {
		t.Fatal("страницы не восстанавливают текст")
	}
	// очень длинная строка
	long := Paginate(strings.Repeat("ж", 5000), 1000, 10)
	if len(long) != 5 {
		t.Fatalf("длинная строка: %d", len(long))
	}
	if p := Paginate("", 10, 10); len(p) != 1 {
		t.Fatal(p)
	}
}

func TestCleanCLI(t *testing.T) {
	in := "\x1b[KCore::System::StartupConfig: Saving (cli).\x1b[K\r\n"
	if got := CleanCLI(in); got != "Core::System::StartupConfig: Saving (cli)." {
		t.Fatalf("%q", got)
	}
	// ESC потерян: остались «[K»
	if got := CleanCLI("[KCore::System: Saving.[K"); got != "Core::System: Saving." {
		t.Fatalf("%q", got)
	}
	if got := CleanCLI("\x1b[1;32mOK\x1b[0m"); got != "OK" {
		t.Fatalf("%q", got)
	}
}

func TestHTMLPaths(t *testing.T) {
	for in, want := range map[string]string{
		"Entware (/opt): /dev/ubi0_0 (ubifs)": "Entware (<code>/opt</code>): <code>/dev/ubi0_0</code> (ubifs)",
		"см. /tmp/mnt/DATA.":                  "см. <code>/tmp/mnt/DATA</code>.",
		"a <b> & https://x.example/opt 4/5":   "a &lt;b&gt; &amp; https://x.example/opt 4/5",
		"МБ/с apps/ backup/":                  "МБ/с apps/ backup/",
	} {
		if g := HTMLPaths(in); g != want {
			t.Fatalf("%q → %q, want %q", in, g, want)
		}
	}
	if !HasPath("x /opt") || HasPath("МБ/с") {
		t.Fatal("HasPath")
	}
}
