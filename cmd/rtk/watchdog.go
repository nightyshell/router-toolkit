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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/safe"
)

var (
	runDir        = envOr("RTK_RUN_DIR", "/tmp/rtk-run")      // tmpfs: без записи на внутренний NAND
	daemonPidFile = filepath.Join(runDir, "rtk-daemon.pid")   // строки: pid, путь к бинарнику, аргументы
	watchdogPid   = filepath.Join(runDir, "rtk-watchdog.pid") // pid сторожа
	heartbeatFile = filepath.Join(runDir, "rtk-alive")        // содержимое = /proc/uptime (с) в момент последнего пульса демона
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
		// Пульс — монотонное время работы роутера (/proc/uptime), а не время на часах: после загрузки
		// NTP может перевести часы вперёд, и пульс «по часам» выглядел бы устаревшим на десятки минут.
		body := strconv.Itoa(os.Getpid())
		if u := uptimeSec(); u >= 0 {
			body = strconv.FormatInt(u, 10)
		}
		if err := os.WriteFile(heartbeatFile, []byte(body+"\n"), 0o644); err != nil {
			log.Printf("сторож: не записать %s: %v", heartbeatFile, err)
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
	// Отметка об остановке ставится синхронно в runDaemon (markStoppedUnlessWatchdogRestart):
	// отдельная горутина могла не успеть до выхода процесса.
	if !env.Cfg.Bool("watchdog.enabled", true) {
		return
	}
	spawnWtchdg()
}

// watchdogRestart — демон завершается по SIGUSR1 от сторожа (зависший демон): rtk-stopped не создаём,
// сторож должен запустить демон снова.
var watchdogRestart atomic.Bool

// WatchdogRestart отмечает, что демон останавливает SIGUSR1 от сторожа rtk-wtchdg, а не пользователь.
func WatchdogRestart() { watchdogRestart.Store(true) }

// uptimeSec — секунды с загрузки из /proc/uptime (монотонные, не зависят от перевода часов); -1, если недоступно.
func uptimeSec() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return -1
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return -1
	}
	s, _, _ := strings.Cut(f[0], ".")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// markStoppedUnlessWatchdogRestart вызывается демоном при завершении по сигналу.
func markStoppedUnlessWatchdogRestart() {
	if watchdogRestart.Load() {
		return // сторож сам перезапускает зависший демон — это не остановка
	}
	markStopped()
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
// Нужны лишь busybox-утилиты: read, sleep, kill, tr, cat. Если возраст пульса узнать нельзя —
// считаем пульс свежим (лучше не убить живой демон, чем убить).
//
// Возраст считается по монотонному времени (/proc/uptime, секунды с загрузки), а не по часам:
// после загрузки часы роутера могут отставать, и NTP переводит их вперёд скачком. Раньше возраст
// брался как «date +%s − mtime файла», и такой скачок сторож принимал за зависший демон.
// Зависший демон сторож просит завершиться сигналом USR1 (не TERM): на TERM демон ставит rtk-stopped,
// как при «S99rtk stop», и сторож уходил бы вместе с ним, оставив бота лежать.
func wdScript(shell string) string {
	return "#!" + shell + `
# rtk-wtchdg — создан rtk; следит, что демон rtk жив и подаёт пульс, и поднимает его после падения/зависания.
RUN=` + shq(runDir) + `
TICK=` + strconv.Itoa(int(wdTick.Seconds())) + `
STALE=` + strconv.Itoa(int(hbStale.Seconds())) + `
LOG=` + shq(wdLog) + `
echo $$ > "$RUN/rtk-watchdog.pid"
trap 'exit 0' TERM INT HUP
# up — монотонные секунды с загрузки; -1, если /proc/uptime недоступен.
up() { u=""; read -r u _ < /proc/uptime 2>/dev/null; u=${u%%.*}; case "$u" in ''|*[!0-9]*) echo -1 ;; *) echo "$u" ;; esac; }
isnum() { case "$1" in ''|*[!0-9]*) return 1 ;; esac; return 0; }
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
hb_sig=""; hb_seen=0; pid_sig=""; pid_seen=0; upd_sig=""; upd_seen=0; prevw=""
while :; do
	sleep "$TICK" & wait $!
	[ -e "$RUN/rtk-stopped" ] && exit 0
	[ "$(cat "$RUN/rtk-watchdog.pid" 2>/dev/null)" = "$$" ] || exit 0
	nowu=$(up)
	# Скачок системных часов между проверками (NTP после загрузки): в этот раз никого не убиваем.
	jump=0; w=$(date +%s 2>/dev/null)
	if isnum "$w" && isnum "$prevw"; then
		dw=$((w - prevw))
		[ "$dw" -lt 0 ] && dw=$((0 - dw))
		dd=$((dw - TICK)); [ "$dd" -lt 0 ] && dd=$((0 - dd))
		[ "$dd" -gt $((TICK * 3 + 60)) ] && jump=1
	fi
	isnum "$w" && prevw=$w
	if [ -e "$RUN/rtk-updating" ]; then
		us=$(sed -n 's/^up=//p' "$RUN/rtk-updating" 2>/dev/null | head -n 1)
		if isnum "$us" && [ "$nowu" -ge 0 ]; then
			a=$((nowu - us))
		else
			sig=$(cat "$RUN/rtk-updating" 2>/dev/null)
			[ "$sig" = "$upd_sig" ] && [ "$upd_seen" -gt 0 ] || { upd_sig=$sig; upd_seen=$nowu; }
			a=$((nowu - upd_seen))
		fi
		[ "$a" -lt 0 ] && a=0
		[ "$nowu" -ge 0 ] && [ "$a" -lt 900 ] && continue
	else
		upd_sig=""; upd_seen=0
	fi
	[ -r "$RUN/rtk-daemon.pid" ] || continue
	pid=""; exe=""; n=0; set --
	while IFS= read -r l; do
		n=$((n+1))
		case $n in 1) pid=$l ;; 2) exe=$l ;; *) [ -n "$l" ] && set -- "$@" "$l" ;; esac
	done < "$RUN/rtk-daemon.pid"
	alive=0; isdaemon "$pid" && alive=1
	if [ $alive = 1 ]; then
		# Возраст pid-файла: сколько сторож видит это же содержимое (файл пишется один раз при старте демона).
		sig="$pid|$exe|$*"
		if [ "$sig" != "$pid_sig" ] || [ "$pid_seen" -le 0 ]; then pid_sig=$sig; pid_seen=$nowu; fi
		p=$((nowu - pid_seen)); [ "$p" -lt 0 ] && p=0
		# Возраст пульса: содержимое rtk-alive — uptime последнего пульса.
		hb=$(cat "$RUN/rtk-alive" 2>/dev/null | tr -d ' \n\r')
		if isnum "$hb" && [ "$nowu" -ge 0 ]; then
			h=$((nowu - hb))
			if [ "$h" -lt 0 ]; then h=0; hb_sig=""; hb_seen=0; fi
		else
			h=0
		fi
		if [ "$jump" = 0 ] && [ "$nowu" -ge 0 ] && [ "$h" -gt "$STALE" ] && [ "$p" -gt "$STALE" ]; then
			echo "$(date '+%Y/%m/%d %H:%M:%S') rtk-wtchdg: демон (pid $pid) без пульса ${h} с — завис, перезапускаю" >> "$LOG"
			kill -USR1 "$pid" 2>/dev/null; sleep 3
			isdaemon "$pid" && kill -KILL "$pid" 2>/dev/null && sleep 1
			alive=0; missed=1
		fi
	fi
	[ $alive = 1 ] && { missed=0; continue; }
	[ -n "$exe" ] || continue
	missed=$((missed+1)); [ $missed -lt 2 ] && continue
	now=$nowu; keep=""; cnt=0
	for t in $starts; do
		dt=$((now - t)); [ "$dt" -lt 0 ] && dt=0
		[ "$dt" -lt 600 ] && { keep="$keep $t"; cnt=$((cnt+1)); }
	done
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
