//go:build !no_remote

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
)

func cfTestEnv(t *testing.T) (*core.Env, *bytes.Buffer) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rtk.conf")
	os.WriteFile(p, []byte("tunnel.providers = srv.us,loca.lt,cloudflared\n"), 0o600)
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &core.Env{Cfg: c, Out: &out}, &out
}

func cfFake(t *testing.T, e tunnel.CFEnv) {
	t.Helper()
	oldP, oldI := cfProbe, cfInstalled
	cfProbe = func() tunnel.CFEnv { return e }
	cfInstalled = func() bool { return e.Installed }
	t.Cleanup(func() { cfProbe, cfInstalled = oldP, oldI })
}

func TestCloudflaredOffByDefault(t *testing.T) {
	env, _ := cfTestEnv(t)
	cfFake(t, tunnel.CFEnv{TotalMB: 480, AvailMB: 200, Installed: true}) // установлен, но не включён
	if slices.Contains(tunnelOrder(env), "cloudflared") {
		t.Fatal("cloudflared в «Открыть доступ» без явного включения")
	}
	dbgMu.Lock()
	old := dbgEnv
	dbgEnv = env
	dbgMu.Unlock()
	defer func() { dbgMu.Lock(); dbgEnv = old; dbgMu.Unlock() }()
	for _, p := range debugProviders() {
		if strings.Contains(p, "cloudflared") {
			t.Fatal("cloudflared в отладке без явного включения:", p)
		}
	}
}

func TestCloudflaredOptInAndOff(t *testing.T) {
	env, out := cfTestEnv(t)
	cfFake(t, tunnel.CFEnv{TotalMB: 480, AvailMB: 200, Installed: true})
	if err := cmdCloudflare(context.Background(), env, []string{"on"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tunnelOrder(env), "cloudflared") {
		t.Fatal("после включения cloudflared должен быть в списке")
	}
	if err := cmdCloudflare(context.Background(), env, []string{"off"}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(tunnelOrder(env), "cloudflared") {
		t.Fatal("после выключения cloudflared не должен запускаться")
	}
	if !strings.Contains(out.String(), "выключен") {
		t.Fatal(out.String())
	}
}

func TestCloudflaredInstallPrefersUSB(t *testing.T) {
	env, _ := cfTestEnv(t)
	cfFake(t, tunnel.CFEnv{TotalMB: 480, AvailMB: 200, OptFreeMB: 200, USB: "/tmp/mnt/USBX", USBFreeMB: 900})
	var got string
	old := cfInstall
	cfInstall = func(_ context.Context, _ string, usb string, _ io.Writer) error { got = "usb=" + usb; return nil }
	defer func() { cfInstall = old }()
	if err := cmdCloudflare(context.Background(), env, []string{"on"}); err != nil {
		t.Fatal(err)
	}
	if got != "usb=/tmp/mnt/USBX" || !cfEnabled(env) {
		t.Fatal(got)
	}
}

func TestCloudflaredRefusedOnSmallRouter(t *testing.T) {
	env, _ := cfTestEnv(t)
	cfFake(t, tunnel.CFEnv{TotalMB: 240, AvailMB: 120, OptFreeMB: 200})
	called := false
	old := cfInstall
	cfInstall = func(context.Context, string, string, io.Writer) error { called = true; return nil }
	defer func() { cfInstall = old }()
	if err := cmdCloudflare(context.Background(), env, []string{"on"}); err == nil || called || cfEnabled(env) {
		t.Fatal("на роутере с малой памятью ставить нельзя", err, called)
	}
	if note, row := cfOffer(env, 0); row != nil || !strings.Contains(note, "мало памяти") {
		t.Fatal(note, row)
	}
}

func TestCloudflaredOfferOnlyWhenAllFailed(t *testing.T) {
	env, _ := cfTestEnv(t)
	cfFake(t, tunnel.CFEnv{TotalMB: 480, AvailMB: 200, OptFreeMB: 200})
	if note, row := cfOffer(env, 1); note != "" || row != nil {
		t.Fatal("туннель поднялся — не предлагать")
	}
	if _, row := cfOffer(env, 0); row == nil || row[0][1] != "c:remote_cloudflare" {
		t.Fatal(row)
	}
	env.Cfg.Update(map[string]string{cfKey: "1"})
	if note, row := cfOffer(env, 0); note != "" || row != nil {
		t.Fatal("уже включён — не предлагать")
	}
}
