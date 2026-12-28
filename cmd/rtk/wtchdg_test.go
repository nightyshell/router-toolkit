package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type wdEnv struct {
	run, log, starts, fake string
	wd                     *exec.Cmd
}

// fake rtk: при каждом запуске дописывает строку в starts, затем «работает».
func newWd(t *testing.T) *wdEnv {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("нет /bin/sh")
	}
	d := t.TempDir()
	e := &wdEnv{run: filepath.Join(d, "run"), log: filepath.Join(d, "wd.log"), starts: filepath.Join(d, "starts"), fake: filepath.Join(d, "bin/rtk")}
	os.MkdirAll(e.run, 0o755)
	os.MkdirAll(filepath.Dir(e.fake), 0o755)
	os.WriteFile(e.fake, []byte("#!/bin/sh\necho $$ >> "+shq(e.starts)+"\nwhile :; do sleep 1; done\n"), 0o755)
	oldR, oldT, oldS, oldL := runDir, wdTick, hbStale, wdLog
	runDir, wdTick, hbStale, wdLog = e.run, time.Second, 2*time.Second, e.log
	t.Cleanup(func() {
		runDir, wdTick, hbStale, wdLog = oldR, oldT, oldS, oldL
		if e.wd != nil && e.wd.Process != nil {
			e.wd.Process.Kill()
			e.wd.Wait()
		}
		// убрать фейковые демоны
		b, _ := os.ReadFile(e.starts)
		for _, l := range strings.Fields(string(b)) {
			if p, _ := strconv.Atoi(l); p > 1 {
				syscall.Kill(p, syscall.SIGKILL)
			}
		}
	})
	return e
}

func (e *wdEnv) startDaemon(t *testing.T) int {
	c := exec.Command("/bin/sh", e.fake, "daemon")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go c.Wait()
	time.Sleep(200 * time.Millisecond)
	e.pidfile(c.Process.Pid)
	os.WriteFile(filepath.Join(e.run, "rtk-alive"), nil, 0o644)
	return c.Process.Pid
}

func (e *wdEnv) pidfile(pid int) {
	os.WriteFile(filepath.Join(e.run, "rtk-daemon.pid"), []byte(strconv.Itoa(pid)+"\n"+e.fake+"\ndaemon\n"), 0o644)
}

func (e *wdEnv) startWd(t *testing.T) {
	script := filepath.Join(e.run, wdName)
	os.WriteFile(script, []byte(wdScript("/bin/sh")), 0o755)
	e.wd = exec.Command(script)
	if err := e.wd.Start(); err != nil {
		t.Fatal(err)
	}
}

func (e *wdEnv) nStarts() int {
	b, _ := os.ReadFile(e.starts)
	return len(strings.Fields(string(b)))
}

func waitFor(d time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if f() {
			return true
		}
	}
	return f()
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil && procState(pid) != "Z" }

func procState(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	f := strings.Fields(string(b))
	if len(f) > 2 {
		return f[2]
	}
	return ""
}

func TestWtchdgComm(t *testing.T) {
	e := newWd(t)
	e.startWd(t)
	if !waitFor(2*time.Second, func() bool { return procComm(e.wd.Process.Pid) == wdName }) {
		t.Fatalf("comm = %q", procComm(e.wd.Process.Pid))
	}
	if !waitFor(2*time.Second, func() bool {
		p, _ := readPidFile(filepath.Join(e.run, "rtk-watchdog.pid"))
		return p == e.wd.Process.Pid
	}) {
		t.Fatal("pid-файл сторожа")
	}
}

func TestWtchdgLeavesHealthyDaemon(t *testing.T) {
	e := newWd(t)
	pid := e.startDaemon(t)
	e.startWd(t)
	stop := time.Now().Add(4 * time.Second)
	for time.Now().Before(stop) {
		now := time.Now()
		os.Chtimes(filepath.Join(e.run, "rtk-alive"), now, now)
		time.Sleep(300 * time.Millisecond)
	}
	if !alive(pid) || e.nStarts() != 1 {
		t.Fatal("здоровый демон тронут", alive(pid), e.nStarts())
	}
}

func TestWtchdgRestartsDead(t *testing.T) {
	e := newWd(t)
	e.pidfile(999999)
	e.startWd(t)
	if !waitFor(6*time.Second, func() bool { return e.nStarts() >= 1 }) {
		t.Fatal("мёртвый демон не перезапущен")
	}
}

func TestWtchdgKillsStale(t *testing.T) {
	e := newWd(t)
	pid := e.startDaemon(t)
	// пульс записан «при загрузке» (uptime 0) и больше не обновлялся
	os.WriteFile(filepath.Join(e.run, "rtk-alive"), []byte("0\n"), 0o644)
	e.startWd(t)
	if !waitFor(12*time.Second, func() bool { return !alive(pid) && e.nStarts() >= 2 }) {
		t.Fatal("зависший демон не перезапущен", alive(pid), e.nStarts())
	}
}

func TestWtchdgSkipsWhileUpdating(t *testing.T) {
	e := newWd(t)
	e.pidfile(999999)
	os.WriteFile(filepath.Join(e.run, "rtk-updating"), nil, 0o644)
	e.startWd(t)
	time.Sleep(4 * time.Second)
	if e.nStarts() != 0 {
		t.Fatal("во время обновления сторож не вмешивается")
	}
}

func TestWtchdgIntentionalStop(t *testing.T) {
	e := newWd(t)
	e.pidfile(999999)
	os.WriteFile(filepath.Join(e.run, "rtk-stopped"), nil, 0o644)
	e.startWd(t)
	done := make(chan error, 1)
	go func() { done <- e.wd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("сторож не вышел после rtk-stopped")
	}
	e.wd = nil
	if e.nStarts() != 0 {
		t.Fatal("намеренно остановленный rtk поднят")
	}
	// SIGTERM от демона (markStopped) — выход сразу, без запуска
	os.Remove(filepath.Join(e.run, "rtk-stopped"))
	e.startWd(t)
	time.Sleep(300 * time.Millisecond)
	oldSF, oldWP := stoppedFile, watchdogPid
	defer func() { stoppedFile, watchdogPid = oldSF, oldWP }()
	stoppedFile = filepath.Join(e.run, "rtk-stopped")
	watchdogPid = filepath.Join(e.run, "rtk-watchdog.pid")
	markStopped()
	go func() { done <- e.wd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("сторож не вышел по SIGTERM")
	}
	e.wd = nil
	time.Sleep(1500 * time.Millisecond)
	if e.nStarts() != 0 {
		t.Fatal("после остановки — запуск")
	}
}

// uptimeNow — целые секунды /proc/uptime.
func uptimeNow(t *testing.T) int64 {
	t.Helper()
	u := uptimeSec()
	if u < 0 {
		t.Skip("нет /proc/uptime")
	}
	return u
}

func fakeDate(t *testing.T, e *wdEnv, body string) string {
	t.Helper()
	fakebin := filepath.Join(filepath.Dir(e.run), "fakebin")
	os.MkdirAll(fakebin, 0o755)
	realDate, err := exec.LookPath("date")
	if err != nil {
		t.Skip("нет date")
	}
	os.WriteFile(filepath.Join(fakebin, "date"), []byte("#!/bin/sh\n"+strings.ReplaceAll(body, "@DATE@", realDate)), 0o755)
	return fakebin
}

func (e *wdEnv) startWdPath(t *testing.T, fakebin string) {
	script := filepath.Join(e.run, wdName)
	os.WriteFile(script, []byte(wdScript("/bin/sh")), 0o755)
	e.wd = exec.Command(script)
	e.wd.Env = append(os.Environ(), "PATH="+fakebin+":"+os.Getenv("PATH"))
	if err := e.wd.Start(); err != nil {
		t.Fatal(err)
	}
}

// Скачок системных часов вперёд (NTP после загрузки) и старые mtime не должны выглядеть как зависший демон.
func TestWtchdgClockJumpNoKill(t *testing.T) {
	e := newWd(t)
	u := uptimeNow(t)
	pid := e.startDaemon(t)
	aliveF := filepath.Join(e.run, "rtk-alive")
	os.WriteFile(aliveF, []byte(strconv.FormatInt(u, 10)+"\n"), 0o644)
	// mtime «до перевода часов»: на 30 минут раньше текущего времени
	old := time.Now().Add(-30 * time.Minute)
	os.Chtimes(aliveF, old, old)
	os.Chtimes(filepath.Join(e.run, "rtk-daemon.pid"), old, old)
	fb := fakeDate(t, e, "if [ \"$1\" = \"+%s\" ]; then echo $(( $(@DATE@ +%s) + 1770 )); exit 0; fi\nexec @DATE@ \"$@\"\n")
	e.startWdPath(t, fb)
	stop := time.Now().Add(6 * time.Second)
	for time.Now().Before(stop) {
		os.WriteFile(aliveF, []byte(strconv.FormatInt(uptimeSec(), 10)+"\n"), 0o644)
		os.Chtimes(aliveF, old, old) // mtime остаётся «старым»
		time.Sleep(300 * time.Millisecond)
	}
	logb, _ := os.ReadFile(e.log)
	if !alive(pid) || e.nStarts() != 1 || strings.Contains(string(logb), "без пульса") {
		t.Fatalf("скачок часов принят за зависание: alive=%v starts=%d log=%s", alive(pid), e.nStarts(), logb)
	}
}

// Даже если пульс устарел, скачок часов между проверками сторожа запрещает убийство в этот раз.
func TestWtchdgClockJumpSkipsStaleCheck(t *testing.T) {
	e := newWd(t)
	uptimeNow(t)
	pid := e.startDaemon(t)
	os.WriteFile(filepath.Join(e.run, "rtk-alive"), []byte("0\n"), 0o644) // пульс «устарел»
	cnt := filepath.Join(filepath.Dir(e.run), "cnt")
	fb := fakeDate(t, e, "if [ \"$1\" = \"+%s\" ]; then n=$(cat "+shq(cnt)+" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "+shq(cnt)+"; echo $(( $(@DATE@ +%s) + n * 1770 )); exit 0; fi\nexec @DATE@ \"$@\"\n")
	e.startWdPath(t, fb)
	time.Sleep(7 * time.Second)
	if !alive(pid) {
		t.Fatal("при скачущих часах сторож убил демон")
	}
}
