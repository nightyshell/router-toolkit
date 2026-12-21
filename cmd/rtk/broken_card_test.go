package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/core"
)

type capUI struct {
	prompt string
	opts   []core.Choice
}

func (u *capUI) Choose(_ context.Context, p string, o []core.Choice) (string, error) {
	u.prompt, u.opts = p, o
	return "", core.ErrCancelled
}
func (u *capUI) Confirm(context.Context, string, string) (bool, error) { return false, nil }

func TestBrokenUSBCard(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt"), 0o755)
	os.Symlink(filepath.Join(t.TempDir(), "gone/opt/zapret2"), filepath.Join(root, "opt/zapret2"))
	old := appRoot
	appRoot = root
	defer func() { appRoot = old }()
	ui := &capUI{}
	var out bytes.Buffer
	_ = cmdAppCatalog(context.Background(), &core.Env{UI: ui, Out: &out}, []string{"z2k"})
	if !strings.Contains(ui.prompt, "файлы на USB пропали") || regexp.MustCompile(`(^|\s)/[a-z]`).MatchString(ui.prompt) {
		t.Fatalf("%q", ui.prompt)
	}
	if len(ui.opts) == 0 || ui.opts[0].ID != "clean" || !ui.opts[0].Half {
		t.Fatalf("%+v", ui.opts)
	}
	for _, o := range ui.opts {
		if o.ID == "update" || o.ID == "uninstall" {
			t.Fatal("сломанное приложение не «установлено»")
		}
	}
	// список каталога: значок «нет файлов на USB»
	ui2 := &capUI{}
	_ = cmdAppCatalog(context.Background(), &core.Env{UI: ui2, Out: &out}, nil)
	found := false
	for _, o := range ui2.opts {
		if o.ID == "z2k" && strings.Contains(o.Label, "нет файлов на USB") {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", ui2.opts)
	}
}
