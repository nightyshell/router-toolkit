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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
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
	_ = os.Remove(stoppedFile) // демон запущен — сторож снова в деле
	safe.Go("сторож: штатная остановка", func() {
		<-ctx.Done() // ctx отменяется только SIGTERM/SIGINT (S99rtk stop, killall rtk)
		markStopped()
	})
	if !env.Cfg.Bool("watchdog.enabled", true) {
		return
	}
	spawnWtchdg()
}

// markStopped: rtk остановили намеренно — сторож не должен его поднимать. Флаг в tmpfs, сторожу — SIGTERM.
func markStopped() {
	_ = os.WriteFile(stoppedFile, nil, 0o644)
	if pid, _ := readPidFile(watchdogPid); pid > 1 && (procComm(pid) == wdName || procMatches(pid, "watchdog")) {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}

// procComm — имя процесса (/proc/<pid>/comm).
func procComm(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// spawnWtchdg запускает (или оставляет уже работающий) shell-сторож rtk-wtchdg; старого Go-сторожа гасит.
func spawnWtchdg() {
	if pid, _ := readPidFile(watchdogPid); pid > 1 {
		switch {
		case procComm(pid) == wdName:
			return // уже следит
		case procMatches(pid, "watchdog"):
			_ = syscall.Kill(pid, syscall.SIGTERM) // сторож прежних версий (Go, ~10 МБ)
		}
	}
	script := filepath.Join(runDir, wdName)
	if err := os.WriteFile(script+".tmp", []byte(wdScript(wdShell())), 0o755); err != nil {
		log.Printf("сторож: не записать %s: %v", script, err)
		return
	}
	if err := os.Rename(script+".tmp", script); err != nil {
		log.Printf("сторож: %v", err)
		return
	}
	cmd := exec.Command(script) // запуск самого файла: comm = rtk-wtchdg
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = daemonEnv() // перезапущенный сторожем демон сам выберет бюджет по RAM
	cmd.Dir = "/"
	if err := cmd.Start(); err != nil {
		log.Printf("сторож: не запустился: %v", err)
		return
	}
	log.Printf("сторож: запущен %s (pid %d)", wdName, cmd.Process.Pid)
	safe.Go("сторож: wait", func() { _ = cmd.Wait() })
}

const wdName = "rtk-wtchdg"

// wdLog — журнал сторожа (tmpfs; подменяется в тестах).
var wdLog = "/tmp/rtk.log"

var stoppedFile = filepath.Join(runDir, "rtk-stopped")

// wdShell — /opt/bin/sh (busybox), если есть: /bin/sh на Keenetic — обёртка с причудами.
func wdShell() string {
	if fi, err := os.Stat("/opt/bin/sh"); err == nil && !fi.IsDir() {
		return "/opt/bin/sh"
	}
	return "/bin/sh"
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// wdScript — сторож на sh (~0,3–0,5 МБ вместо ~10 МБ у Go-процесса). Пишет только в tmpfs (свой pid).
// Нужны лишь busybox-утилиты: date (+%s, -r), sleep, kill, tr, cat. Если возраст файла узнать нельзя —
// считаем пульс свежим (лучше не убить живой демон, чем убить).
func wdScript(shell string) string {
	return "#!" + shell + `
# rtk-wtchdg — создан rtk; следит, что демон rtk жив и подаёт пульс, и поднимает его после падения/зависания.
RUN=` + shq(runDir) + `
TICK=` + strconv.Itoa(int(wdTick.Seconds())) + `
STALE=` + strconv.Itoa(int(hbStale.Seconds())) + `
LOG=` + shq(wdLog) + `
echo $$ > "$RUN/rtk-watchdog.pid"
trap 'exit 0' TERM INT HUP
age() { m=$(date -r "$1" +%s 2>/dev/null) || return 1; [ -n "$m" ] || return 1; echo $(( $(date +%s) - m )); }
isdaemon() {
	[ -r "/proc/$1/cmdline" ] || return 1
	c=$(tr '\000' '\n' < "/proc/$1/cmdline" 2>/dev/null)
	case "
$c
" in *"
daemon
"*) ;; *) return 1 ;; esac
	f1=${c%%"
"*}; r=${c#*"
"}; f2=${r%%"
"*}
	case "$f1" in rtk|*/rtk) return 0 ;; esac
	case "$f2" in rtk|*/rtk) return 0 ;; esac # sh /path/rtk daemon (тесты)
	return 1
}
missed=0; starts=""
while :; do
	sleep "$TICK" & wait $!
	[ -e "$RUN/rtk-stopped" ] && exit 0
	[ "$(cat "$RUN/rtk-watchdog.pid" 2>/dev/null)" = "$$" ] || exit 0
	if [ -e "$RUN/rtk-updating" ]; then a=$(age "$RUN/rtk-updating") || a=0; [ "$a" -lt 900 ] && continue; fi
	[ -r "$RUN/rtk-daemon.pid" ] || continue
	pid=""; exe=""; n=0; set --
	while IFS= read -r l; do
		n=$((n+1))
		case $n in 1) pid=$l ;; 2) exe=$l ;; *) [ -n "$l" ] && set -- "$@" "$l" ;; esac
	done < "$RUN/rtk-daemon.pid"
	alive=0; isdaemon "$pid" && alive=1
	if [ $alive = 1 ]; then
		h=$(age "$RUN/rtk-alive") || h=0
		p=$(age "$RUN/rtk-daemon.pid") || p=0
		if [ "$h" -gt "$STALE" ] && [ "$p" -gt "$STALE" ]; then
			echo "$(date '+%Y/%m/%d %H:%M:%S') rtk-wtchdg: демон (pid $pid) без пульса ${h} с — завис, перезапускаю" >> "$LOG"
			kill -TERM "$pid" 2>/dev/null; sleep 3
			isdaemon "$pid" && kill -KILL "$pid" 2>/dev/null && sleep 1
			alive=0; missed=1
		fi
	fi
	[ $alive = 1 ] && { missed=0; continue; }
	[ -n "$exe" ] || continue
	missed=$((missed+1)); [ $missed -lt 2 ] && continue
	now=$(date +%s); keep=""; cnt=0
	for t in $starts; do [ $((now - t)) -lt 600 ] && { keep="$keep $t"; cnt=$((cnt+1)); }; done
	starts=$keep
	if [ $cnt -ge 5 ]; then sleep 300 & wait $!; continue; fi
	starts="$starts $now"
	echo "$(date '+%Y/%m/%d %H:%M:%S') rtk-wtchdg: демон не запущен (pid $pid) — запускаю" >> "$LOG"
	[ -e "$RUN/rtk-stopped" ] && exit 0
	cd / && "$exe" "$@" </dev/null >/dev/null 2>&1 &
	missed=0
done
`
}

// runWatchdog — «rtk watchdog»: теперь сторож — shell-скрипт rtk-wtchdg; команда лишь запускает его
// (если ещё не запущен) и выходит.
func runWatchdog() { spawnWtchdg() }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
