package main

// Сторож демона. Init-скрипт Entware (rc.func) сам процесс не перезапускает: если rtk упал (паника, OOM-killer)
// или завис, бот молчит до перезагрузки роутера. Поэтому демон при старте запускает отдельный маленький процесс
// «rtk watchdog»: раз в 20 с он проверяет, что демон жив и «дышит» (файл-пульс), и при необходимости запускает
// его заново с теми же аргументами. «Остановить rtk» (S99rtk stop = killall rtk) гасит и сторожа — так задумано.

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/safe"
)

var (
	runDir        = envOr("RTK_RUN_DIR", "/tmp/rtk-run")      // tmpfs: без записи на внутренний NAND
	daemonPidFile = filepath.Join(runDir, "rtk-daemon.pid")   // строки: pid, путь к бинарнику, аргументы
	watchdogPid   = filepath.Join(runDir, "rtk-watchdog.pid") // pid сторожа
	heartbeatFile = filepath.Join(runDir, "rtk-alive")        // mtime = последний пульс демона
	wdTick        = envDur("RTK_WD_TICK", 20*time.Second)
	hbEvery       = envDur("RTK_HB_EVERY", 30*time.Second)
	hbStale       = envDur("RTK_HB_STALE", 3*time.Minute) // пульса нет дольше — демон завис (вместе с botStall ≈ 13 мин)
	botStall      = 10 * time.Minute                      // getUpdates не проходил дольше — пульс не пишем
)

func envDur(k string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(k)); err == nil && d > 0 {
		return d
	}
	return def
}

// procMatches: процесс pid — rtk с аргументом arg (защита от повторного использования pid).
func procMatches(pid int, arg string) bool {
	if pid <= 1 {
		return false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	if len(parts) == 0 || !strings.HasPrefix(filepath.Base(parts[0]), "rtk") {
		return false
	}
	for _, p := range parts[1:] {
		if p == arg {
			return true
		}
	}
	return false
}

func readPidFile(path string) (pid int, rest []string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, nil
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	pid, _ = strconv.Atoi(strings.TrimSpace(lines[0]))
	return pid, lines[1:]
}

// startSupervision: вызывается демоном при старте.
func startSupervision(ctx context.Context, env *core.Env) {
	_ = os.MkdirAll(filepath.Dir(daemonPidFile), 0o755)
	exe, err := os.Executable()
	if err != nil {
		exe = os.Args[0]
	}
	body := strconv.Itoa(os.Getpid()) + "\n" + exe + "\n" + strings.Join(os.Args[1:], "\n") + "\n"
	if err := os.WriteFile(daemonPidFile, []byte(body), 0o644); err != nil {
		log.Printf("сторож: не записать %s: %v", daemonPidFile, err)
		return
	}
	botOn := env.Cfg.Bool("bot.enabled", false)
	touch := func() {
		if botOn {
			if d := safe.SinceProgress(); d > botStall {
				log.Printf("сторож: цикл опроса Telegram не отмечался %v — пульс не пишу (сторож перезапустит демон)", d.Round(time.Second))
				return
			}
		}
		now := time.Now()
		if err := os.Chtimes(heartbeatFile, now, now); err != nil {
			_ = os.WriteFile(heartbeatFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
		}
	}
	touch()
	safe.Go("пульс", func() {
		t := time.NewTicker(hbEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				touch()
			}
		}
	})
	if !env.Cfg.Bool("watchdog.enabled", true) {
		return
	}
	if pid, _ := readPidFile(watchdogPid); procMatches(pid, "watchdog") {
		return
	}
	cmd := exec.Command(exe, "watchdog")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = watchdogEnv() // свой бюджет: GOMEMLIMIT=8MiB, GOGC=20
	if err := cmd.Start(); err != nil {
		log.Printf("сторож: не запустился: %v", err)
		return
	}
	log.Printf("сторож: запущен (pid %d)", cmd.Process.Pid)
	safe.Go("сторож: wait", func() { _ = cmd.Wait() })
}

// runWatchdog — тело процесса «rtk watchdog».
func runWatchdog() {
	debug.SetMemoryLimit(8 << 20)
	debug.SetGCPercent(25)
	if err := rlog.Setup(rlog.DefaultPath); err != nil {
		log.SetFlags(log.LstdFlags)
	}
	if pid, _ := readPidFile(watchdogPid); pid != os.Getpid() && procMatches(pid, "watchdog") {
		return // уже есть сторож
	}
	_ = os.WriteFile(watchdogPid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	log.Printf("сторож (pid %d): слежу за демоном rtk", os.Getpid())
	missed := 0
	var starts []time.Time
	for {
		time.Sleep(wdTick)
		safe.Run("сторож", func() { missed = watchdogStep(missed, &starts) })
	}
}

func watchdogStep(missed int, starts *[]time.Time) int {
	pid, rest := readPidFile(daemonPidFile)
	alive := procMatches(pid, "daemon")
	if alive {
		if st, err := os.Stat(heartbeatFile); err == nil && time.Since(st.ModTime()) > hbStale {
			if pst, err := os.Stat(daemonPidFile); err == nil && time.Since(pst.ModTime()) > hbStale {
				rlog.PersistEvent("сторож: демон (pid %d) не подаёт пульс %v — завис, убиваю", pid, time.Since(st.ModTime()).Round(time.Second))
				_ = syscall.Kill(pid, syscall.SIGKILL)
				time.Sleep(3 * time.Second)
				alive = false
				missed = 1 // сразу перезапускаем
			}
		}
	}
	if alive {
		return 0
	}
	if len(rest) < 1 || rest[0] == "" {
		return 0 // демон ещё ни разу не регистрировался — запускать нечего
	}
	missed++
	if missed < 2 { // дать шанс штатному перезапуску (S99rtk restart) — он заодно гасит сторожа
		return missed
	}
	// не чаще 5 запусков за 10 минут: не крутиться в цикле падений
	now := time.Now()
	var recent []time.Time
	for _, t := range *starts {
		if now.Sub(t) < 10*time.Minute {
			recent = append(recent, t)
		}
	}
	*starts = recent
	if len(recent) >= 5 {
		log.Printf("сторож: демон падает слишком часто (5 запусков за 10 мин), пауза")
		time.Sleep(5 * time.Minute)
		return missed
	}
	*starts = append(*starts, now)
	exe, args := rest[0], []string{}
	for _, a := range rest[1:] {
		if a != "" {
			args = append(args, a)
		}
	}
	log.Printf("сторож: демон не запущен (pid %d) — запускаю: %s %s", pid, filepath.Base(exe), strings.Join(args, " "))
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = daemonEnv() // без унаследованных лимитов сторожа: демон сам выберет бюджет по RAM
	if err := cmd.Start(); err != nil {
		log.Printf("сторож: запуск не удался: %v", err)
		return missed
	}
	go func() { _ = cmd.Wait() }()
	return 0
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
