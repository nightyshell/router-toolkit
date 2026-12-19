package main

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/core"
)

// Пользователь не должен видеть синтаксис команд и служебные пометки ни в вопросах подтверждения,
// ни в названиях разделов меню.
func TestConfirmTextsHuman(t *testing.T) {
	n := 0
	for _, m := range core.Modules() {
		for _, c := range m.Commands() {
			if !c.Admin {
				continue
			}
			n++
			txt := core.ConfirmText(&c)
			for _, bad := range []string{"[", "]", "<", ">", "cli-doc", "rci-used", "unverified", "opkg", "ndmc", "--", "iface_", "interface "} {
				if strings.Contains(txt, bad) {
					t.Errorf("%s_%s: в тексте подтверждения %q: %q", m.Name(), c.Name, bad, txt)
				}
			}
			if strings.Contains(txt, c.Name) && strings.Contains(c.Name, "_") {
				t.Errorf("%s_%s: в тексте внутреннее имя команды: %q", m.Name(), c.Name, txt)
			}
		}
	}
	if n < 5 {
		t.Fatalf("опасных команд подозрительно мало: %d", n)
	}
}

func TestMenuSectionsKnown(t *testing.T) {
	allowed := map[string]bool{}
	var walk func(string)
	walk = func(sec string) {
		if allowed[sec] {
			return
		}
		allowed[sec] = true
		for _, c := range menu.Children[sec] {
			walk(c)
		}
	}
	for _, b := range menu.Blocks {
		walk(b)
	}
	for _, m := range core.Modules() {
		for _, c := range m.Commands() {
			if c.TG && c.Menu != "" && !allowed[c.Menu] {
				t.Errorf("%s_%s: неизвестный раздел меню %q", m.Name(), c.Name, c.Menu)
			}
		}
	}
}

// Команды, которым нужен аргумент (Input), должны быть описаны для бота: иначе кнопка даст «нужен аргумент».
func TestNoMenuButtonNeedsBareArgument(t *testing.T) {
	needArg := map[string]bool{"router_iface_up": true, "router_iface_down": true, "pkg_install": true, "pkg_remove": true, "pkg_profile": true}
	for _, m := range core.Modules() {
		for _, c := range m.Commands() {
			if c.TG && c.Menu != "" && needArg[m.Name()+"_"+c.Name] {
				t.Errorf("%s_%s требует аргумент, но выведена кнопкой меню", m.Name(), c.Name)
			}
		}
	}
}
