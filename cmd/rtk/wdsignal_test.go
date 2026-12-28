package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
)

func TestMain(m *testing.M) {
	if os.Getenv("RTK_TEST_DAEMON") == "1" {
		cfg, err := config.Load(filepath.Join(os.TempDir(), "rtk-test-nonexistent.conf"))
		if err != nil {
			os.Exit(3)
		}
		env := &core.Env{Cfg: cfg, Out: os.Stdout, UI: core.NewCLIUI()}
		runDaemon(testSignalCtx(), env)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Настоящий демон rtk: SIGUSR1 от сторожа не оставляет rtk-stopped, а SIGTERM (S99rtk stop) — оставляет.
func TestDaemonWatchdogSignalDoesNotMarkStopped(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(exe), "rtk") {
		t.Skip("имя тестового бинарника не начинается с rtk")
	}
	for _, tc := range []struct {
		name    string
		sig     syscall.Signal
		stopped bool
	}{{"USR1 от сторожа", syscall.SIGUSR1, false}, {"TERM от stop", syscall.SIGTERM, true}} {
		d := t.TempDir()
		run := filepath.Join(d, "run")
		os.MkdirAll(run, 0o755)
		c := exec.Command(exe, "daemon")
		c.Env = append(os.Environ(), "RTK_TEST_DAEMON=1", "RTK_RUN_DIR="+run)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		pid := c.Process.Pid
		if !waitFor(5*time.Second, func() bool {
			_, err := os.Stat(filepath.Join(run, "rtk-daemon.pid"))
			return err == nil
		}) {
			c.Process.Kill()
			t.Fatal("демон не записал pid-файл")
		}
		// пульс записан монотонным временем
		hb, _ := os.ReadFile(filepath.Join(run, "rtk-alive"))
		if _, err := strconv.Atoi(strings.TrimSpace(string(hb))); err != nil {
			t.Errorf("%s: пульс не uptime: %q", tc.name, hb)
		}
		syscall.Kill(pid, tc.sig)
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			c.Process.Kill()
			t.Fatalf("%s: демон не завершился", tc.name)
		}
		_, err := os.Stat(filepath.Join(run, "rtk-stopped"))
		got := err == nil
		if got != tc.stopped {
			t.Errorf("%s: rtk-stopped=%v, ожидалось %v", tc.name, got, tc.stopped)
		}
	}
}

// Сквозной сценарий инцидента: сторож считает демон зависшим, шлёт сигнал, демон завершается,
// сторож остаётся и запускает демон снова; rtk-stopped не появляется.
func TestWtchdgRestartsRealDaemonAfterHang(t *testing.T) {
	exe, err := os.Executable()
	if err != nil || !strings.HasPrefix(filepath.Base(exe), "rtk") {
		t.Skip("имя тестового бинарника не начинается с rtk")
	}
	e := newWd(t)
	// сторож узнаёт демон по имени rtk (как /opt/bin/rtk на роутере)
	link := filepath.Join(filepath.Dir(e.run), "rtk")
	// копия, а не симлинк: os.Executable() возвращает настоящий путь
	if b, err := os.ReadFile(exe); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(link, b, 0o755); err != nil {
		t.Fatal(err)
	}
	exe = link
	t.Setenv("RTK_TEST_DAEMON", "1") // перезапущенный сторожем демон тоже должен работать как демон
	t.Setenv("RTK_RUN_DIR", e.run)
	// настоящий демон вместо sh-заглушки; при перезапуске сторож запускает exe с аргументом daemon
	c := exec.Command(exe, "daemon")
	c.Env = append(os.Environ(), "RTK_TEST_DAEMON=1", "RTK_RUN_DIR="+e.run)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go c.Wait()
	pid := c.Process.Pid
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	if !waitFor(5*time.Second, func() bool { _, err := os.Stat(filepath.Join(e.run, "rtk-daemon.pid")); return err == nil }) {
		t.Fatal("демон не стартовал")
	}
	// pid-файл настоящего демона указывает на exe; сторож перезапустит его же
	os.WriteFile(filepath.Join(e.run, "rtk-alive"), []byte("0\n"), 0o644)
	e.startWd(t)
	restarted := func() bool {
		p, _ := readPidFile(filepath.Join(e.run, "rtk-daemon.pid"))
		return p > 1 && p != pid && procMatches(p, "daemon")
	}
	ok := waitFor(15*time.Second, restarted)
	p, _ := readPidFile(filepath.Join(e.run, "rtk-daemon.pid"))
	if p != pid {
		t.Cleanup(func() { syscall.Kill(p, syscall.SIGKILL) })
	}
	_, serr := os.Stat(filepath.Join(e.run, "rtk-stopped"))
	wdAlive := alive(e.wd.Process.Pid)
	logb, _ := os.ReadFile(e.log)
	if !ok || serr == nil || !wdAlive {
		t.Fatalf("после «зависания»: перезапущен=%v rtk-stopped=%v сторож жив=%v\n%s", ok, serr == nil, wdAlive, logb)
	}
}

func testSignalCtx() context.Context {
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx
}
