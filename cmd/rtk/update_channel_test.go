package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
)

func TestUpdateChannelCLIAndChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"tag_name":"v99.1.0-dev","prerelease":true},{"tag_name":"v99.0.0","prerelease":false}]`)
	}))
	defer srv.Close()
	oldAPI, oldSite := selfupdate.APIBase, selfupdate.SiteBase
	selfupdate.APIBase, selfupdate.SiteBase = srv.URL, srv.URL
	defer func() { selfupdate.APIBase, selfupdate.SiteBase = oldAPI, oldSite }()

	cfg, err := config.Load(filepath.Join(t.TempDir(), "rtk.conf"))
	if err != nil {
		t.Fatal(err)
	}
	env := &core.Env{Cfg: cfg}
	ctx := context.Background()

	relMu.Lock()
	relAt, relCh, relOK, relCache = time.Time{}, "", false, UpdateInfo{}
	relMu.Unlock()

	probe := updReleaseProbe(env)
	check := func(want string) {
		t.Helper()
		i, err := updCheck(ctx, env, false)
		if err != nil || i.Latest != want {
			t.Fatalf("check: %+v %v, want %s", i, err, want)
		}
		if tag, _, ok := probe(ctx); !ok || tag != want {
			t.Fatalf("notification: %s %v, want %s", tag, ok, want)
		}
	}
	check("v99.0.0")
	if rc := runUpdateCLI(ctx, env, []string{"channel", "dev"}); rc != 0 {
		t.Fatal(rc)
	}
	check("v99.1.0-dev")
	if rc := runSelfUpdate(ctx, env, []string{"channel", "main"}); rc != 0 {
		t.Fatal(rc)
	}
	check("v99.0.0")
	if rc := runUpdateCLI(ctx, env, []string{"channel", "bad"}); rc == 0 {
		t.Fatal("invalid channel accepted")
	}
	if updChannel(env) != "main" {
		t.Fatal(updChannel(env))
	}
}
