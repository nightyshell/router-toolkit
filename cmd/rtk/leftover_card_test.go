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

func TestOrphanScriptsCard(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "opt/etc/init.d"), 0o755)
	for _, n := range []string{"S99zapret2", "S96z2k-webpanel"} {
		os.WriteFile(filepath.Join(root, "opt/etc/init.d", n), nil, 0o755)
	}
	old := appRoot
	appRoot = root
	defer func() { appRoot = old }()
	ui := &capUI{}
	var out bytes.Buffer
	_ = cmdAppCatalog(context.Background(), &core.Env{UI: ui, Out: &out}, []string{"z2k"})
	if !strings.Contains(ui.prompt, "остались хвосты от прежней установки") || !strings.Contains(ui.prompt, "S99zapret2") ||
		regexp.MustCompile(`(^|\s)/[a-z]`).MatchString(ui.prompt) {
		t.Fatalf("%q", ui.prompt)
	}
	if len(ui.opts) == 0 || ui.opts[0].ID != "clean" {
		t.Fatalf("%+v", ui.opts)
	}
	ui2 := &capUI{}
	_ = cmdAppCatalog(context.Background(), &core.Env{UI: ui2, Out: &out}, nil)
	for _, o := range ui2.opts {
		if o.ID == "z2k" && !strings.Contains(o.Label, "остались хвосты") {
			t.Fatalf("%+v", o)
		}
	}
}
