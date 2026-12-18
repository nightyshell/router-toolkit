// Package memlimit: адаптивный бюджет памяти для роутеров с 128 / 256 / 512+ МБ RAM.
// Читает MemTotal из /proc/meminfo и подбирает GOMEMLIMIT, GOGC и лимит размера живого журнала.
// Переменные окружения GOMEMLIMIT и GOGC всегда имеют приоритет.
package memlimit

import (
	"bufio"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// Tier — профиль бюджета памяти.
type Tier struct {
	Name        string // "128MB", "256MB", "512MB+"
	RAMMiB      int    // общий объём RAM из /proc/meminfo (0, если не определён)
	MemLimit    int64  // GOMEMLIMIT в байтах
	GOGC        int    // процент сборки мусора
	LogMaxBytes int64  // максимальный размер живого журнала до ротации
}

// Select выбирает профиль по объёму RAM в МиБ (0 → безопасный средний профиль 256 МБ).
func Select(ramMiB int) Tier {
	switch {
	case ramMiB > 0 && ramMiB <= 160:
		return Tier{Name: "128MB", RAMMiB: ramMiB, MemLimit: 14 << 20, GOGC: 30, LogMaxBytes: 64 << 10}
	case ramMiB > 320:
		return Tier{Name: "512MB+", RAMMiB: ramMiB, MemLimit: 40 << 20, GOGC: 75, LogMaxBytes: 256 << 10}
	default:
		return Tier{Name: "256MB", RAMMiB: ramMiB, MemLimit: 24 << 20, GOGC: 50, LogMaxBytes: 128 << 10}
	}
}

// TotalRAMMiB читает MemTotal из /proc/meminfo (или другого пути в тестах). 0 при ошибке.
func TotalRAMMiB(path string) int {
	if path == "" {
		path = "/proc/meminfo"
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if !strings.HasPrefix(l, "MemTotal:") {
			continue
		}
		fields := strings.Fields(l)
		if len(fields) >= 2 {
			kb, err := strconv.ParseInt(fields[1], 10, 64)
			if err == nil && kb > 0 {
				return int(kb >> 10)
			}
		}
		break
	}
	return 0
}

// Apply определяет RAM и применяет GOMEMLIMIT / GOGC (если они не заданы через env).
func Apply() Tier {
	t := Select(TotalRAMMiB("/proc/meminfo"))
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(t.MemLimit)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(t.GOGC)
	}
	return t
}

// Бюджет сторожа (rtk watchdog): маленький процесс, которому почти не нужна куча.
const (
	WatchdogMemLimit = 8 << 20
	WatchdogGOGC     = 20
)

// WatchdogProcs: GOMAXPROCS для сторожа — 2 на MIPS с RAM ≤ 256 МБ (меньше потоков ОС и их стеков,
// сторож простаивает, на задержки это не влияет); 0 — не менять.
func WatchdogProcs(goarch string, ramMiB int) int {
	if (goarch == "mips" || goarch == "mipsle") && ramMiB > 0 && ramMiB <= 256 {
		return 2
	}
	return 0
}
