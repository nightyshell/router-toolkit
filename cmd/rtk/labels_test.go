package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// Все кнопки бота: валидный UTF-8, короткие, без служебных пометок и синтаксиса команд.
func TestBotButtonLabels(t *testing.T) {
	n := 0
	for _, m := range core.Modules() {
		for _, c := range m.Commands() {
			if !c.TG || c.Menu == "" {
				continue
			}
			n++
			lbl := tgbot.ButtonLabel(&c)
			if !utf8.ValidString(lbl) {
				t.Errorf("%s_%s: невалидный UTF-8: %q", m.Name(), c.Name, lbl)
			}
			if utf8.RuneCountInString(lbl) > 27 {
				t.Errorf("%s_%s: подпись длинная (%d): %q", m.Name(), c.Name, utf8.RuneCountInString(lbl), lbl)
			}
			for _, bad := range []string{"[", "<", ">", "--", "…"} {
				if strings.Contains(lbl, bad) {
					t.Errorf("%s_%s: подпись содержит %q: %q", m.Name(), c.Name, bad, lbl)
				}
			}
			if c.Label == "" {
				t.Errorf("%s_%s: нет отдельной короткой подписи (Label)", m.Name(), c.Name)
			}
			t.Logf("%-18s %-14s %s", c.Menu, m.Name()+"_"+c.Name, lbl)
		}
	}
	if n < 25 {
		t.Fatalf("кнопок мало: %d", n)
	}
}
