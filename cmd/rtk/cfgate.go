package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
)

// cfKey — явное включение резервного Cloudflare (cloudflared). По умолчанию выключен: даже если
// cloudflared установлен, rtk его не запускает.
const cfKey = "tunnel.cloudflared"

func cfEnabled(env *core.Env) bool { return env != nil && env.Cfg.Bool(cfKey, false) }

// cfProbe и cfInstalled подменяются в тестах.
var cfInstalled = func() bool { return tunnel.HaveBinary("cloudflared") }

var cfProbe = func() tunnel.CFEnv {
	e := tunnel.CFEnv{Installed: cfInstalled()}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 2 {
				continue
			}
			kb, _ := strconv.ParseUint(fs[1], 10, 64)
			switch fs[0] {
			case "MemTotal:":
				e.TotalMB = kb >> 10
			case "MemAvailable:":
				e.AvailMB = kb >> 10
			}
		}
		f.Close()
	}
	e.OptFreeMB = freeMB("/opt")
	if u := findUSBDir("APPS", "RTK", "RTKUTIL", "DATA"); u != "" {
		e.USB, e.USBFreeMB = u, freeMB(u)
	}
	return e
}

func freeMB(p string) uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(p, &st) != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize) >> 20
}

// withoutCF убирает cloudflared из списка провайдеров, если он не включён явно.
func withoutCF(env *core.Env, ids []string) []string {
	if cfEnabled(env) {
		return ids
	}
	r := ids[:0:0]
	for _, id := range ids {
		if !strings.Contains(id, "cloudflared") {
			r = append(r, id)
		}
	}
	return r
}
