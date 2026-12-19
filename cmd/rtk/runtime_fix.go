package main

// v0.1.23: бюджет сторожа, окружение перезапускаемого демона, уборка следов ≤ 0.1.21 на флеше,
// подсчёт памяти rtk вместе с дочерними клиентами туннелей.

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/memlimit"
	"github.com/nightyshell/router-toolkit/internal/rlog"
)

// watchdogEnv — окружение для запуска сторожа: свои малые лимиты, а пользовательские
// GOMEMLIMIT/GOGC (если заданы) сохраняются в RTK_DAEMON_*, чтобы сторож вернул их демону.
func watchdogEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "GOMEMLIMIT="):
			out = append(out, "RTK_DAEMON_"+kv)
		case strings.HasPrefix(kv, "GOGC="):
			out = append(out, "RTK_DAEMON_"+kv)
		case strings.HasPrefix(kv, "RTK_DAEMON_GOMEMLIMIT="), strings.HasPrefix(kv, "RTK_DAEMON_GOGC="):
		default:
			out = append(out, kv)
		}
	}
	return append(out, "GOMEMLIMIT=8MiB", "GOGC="+strconv.Itoa(memlimit.WatchdogGOGC))
}

// daemonEnv — окружение демона, которого перезапускает сторож: без лимитов сторожа.
func daemonEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		switch {
		case strings.HasPrefix(kv, "GOMEMLIMIT="), strings.HasPrefix(kv, "GOGC="):
		case strings.HasPrefix(kv, "RTK_DAEMON_"):
			out = append(out, strings.TrimPrefix(kv, "RTK_DAEMON_"))
		default:
			out = append(out, kv)
		}
	}
	return out
}

// applyWatchdogBudget — вызывается в начале rtk watchdog.
func applyWatchdogBudget() {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(memlimit.WatchdogMemLimit)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(memlimit.WatchdogGOGC)
	}
	if n := memlimit.WatchdogProcs(runtime.GOARCH, memlimit.TotalRAMMiB("/proc/meminfo")); n > 0 && os.Getenv("GOMAXPROCS") == "" {
		runtime.GOMAXPROCS(n)
	}
}

// Старые пути (≤ 0.1.21): на части моделей /opt/var/run — UBIFS-флеш, а не tmpfs.
var (
	legacyRunDir   = "/opt/var/run"
	legacyLog      = "/opt/var/log/rtk.log"
	legacyKeep     = 40 // сколько важных строк старого журнала перенести в rtk-events.log
	legacyUpgraded bool // true, если перенесли rtk-updating со старого пути (≤ 0.1.21)
)

// legacyRunFiles — только файлы rtk, ничего чужого.
var legacyRunFiles = []string{
	"rtk-alive", "rtk-daemon.pid", "rtk-watchdog.pid", "rtk-updating", "rtk-debug.json",
	"rtk-access.json", "rtk-bot.ready", "rtk-bot-state.json",
}

// important — строка старого журнала стоит переноса в постоянный журнал событий.
func important(ln string) bool {
	for _, k := range []string{"старт демона", "ПАНИКА", "сторож:", "обновление", "отладка: сессия", "ошибка конфиг"} {
		if strings.Contains(ln, k) {
			return true
		}
	}
	return false
}

// migrateLegacy убирает runtime-файлы rtk из legacyRunDir и сворачивает старый журнал в rtk-events.log.
// Если ничего не найдено — молчит; если сделано — пишет одну строку в постоянный журнал.
func migrateLegacy() {
	if filepath.Clean(legacyRunDir) == filepath.Clean(runDir) {
		return
	}
	var removed []string
	for _, n := range legacyRunFiles {
		p := filepath.Join(legacyRunDir, n)
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		// Блокировку обновления переносим в runDir (не удаляем впустую), чтобы пришёл отчёт «rtk обновлён».
		if n == "rtk-updating" {
			if data, err := os.ReadFile(p); err == nil {
				if _, exists := os.Stat(updateLockPath); os.IsNotExist(exists) {
					_ = os.MkdirAll(filepath.Dir(updateLockPath), 0o755)
					_ = os.WriteFile(updateLockPath, data, 0o644)
					legacyUpgraded = true
				}
			}
		}
		if os.Remove(p) == nil {
			removed = append(removed, n)
		}
	}
	moved, logs := 0, 0
	for _, p := range []string{legacyLog + ".1", legacyLog} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		var keep []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 64<<10)
		for sc.Scan() {
			if ln := sc.Text(); important(ln) {
				keep = append(keep, rlog.ShortErr(ln))
				if len(keep) > legacyKeep {
					keep = keep[1:]
				}
			}
		}
		f.Close()
		for _, ln := range keep {
			rlog.PersistRaw("[старый журнал] " + ln)
		}
		moved += len(keep)
		if os.Remove(p) == nil {
			logs++
		}
	}
	if len(removed) > 0 || logs > 0 {
		rlog.PersistEvent("миграция с ≤0.1.21: удалены файлы %s из %s: %v; старых журналов удалено %d, перенесено важных строк %d",
			"rtk-*", legacyRunDir, removed, logs, moved)
	}
}

// procRSSKB — VmRSS процесса в КБ.
func procRSSKB(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "VmRSS:") {
			if f := strings.Fields(ln); len(f) >= 2 {
				n, _ := strconv.Atoi(f[1])
				return n
			}
		}
	}
	return 0
}

// childrenRSS — суммарный RSS всех потомков pid (клиенты туннелей отладки: ssh, cloudflared и т.п.).
func childrenRSS(procRoot string, pid int) (kb, n int) {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return 0, 0
	}
	parent := map[int]int{}
	rss := map[int]int{}
	for _, e := range ents {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "status"))
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(string(b), "\n") {
			f := strings.Fields(ln)
			if len(f) < 2 {
				continue
			}
			switch f[0] {
			case "PPid:":
				parent[p], _ = strconv.Atoi(f[1])
			case "VmRSS:":
				rss[p], _ = strconv.Atoi(f[1])
			}
		}
	}
	for p := range parent {
		for q, hops := parent[p], 0; q > 1 && hops < 32; q, hops = parent[q], hops+1 {
			if q == pid {
				kb += rss[p]
				n++
				break
			}
		}
	}
	return kb, n
}

// daemonPID — pid работающего демона (для CLI/бота); 0, если не найден.
func daemonPID() int {
	b, err := os.ReadFile(daemonPidFile)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]))
	return n
}

// findUSBDir ищет смонтированный USB-раздел по приоритету меток; возвращает путь (пусто, если нет).
func findUSBDir(labels ...string) string {
	for _, l := range labels {
		p := "/tmp/mnt/" + l
		if rlog.IsMountPoint(p) { // только настоящий раздел, не папка на /opt
			return p
		}
	}
	return ""
}

func parseIntOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}
