package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

// statusData — всё, что показывает карточка «📟 Статус». Поля *Known=false выводятся как «нет данных».
type statusData struct {
	Name                   string
	NetKnown, NetOK        bool
	IPKnown, IPWhite       bool
	ExtIP, WANIP           string
	ClientsKnown           bool
	Online, Total          int
	MemKnown               bool
	MemPct, MemUsed, MemMB int
	Flash                  *flashInfo
	UptimeKnown            bool
	Uptime                 float64
	Fw, Model, Version     string
}

type flashInfo struct {
	Dev, FS     string
	Total, Free uint64
	ReadOnly    bool
}

func renderStatus(d statusData) string {
	var doc render.Doc
	name := d.Name
	if name == "" {
		name = "роутер"
	}
	doc.Title("📟 «" + name + "»")
	doc.Blank()
	switch {
	case !d.NetKnown:
		doc.Raw("🌍 Интернет: нет данных")
	case d.NetOK:
		doc.Raw("🌍 Интернет: ✅ работает")
	default:
		doc.Raw("🌍 Интернет: ❌ недоступен")
	}
	switch {
	case !d.IPKnown:
		doc.Raw("🔓 Адрес: не удалось определить")
	case d.IPWhite:
		doc.Raw("🔓 Адрес: <b>белый</b> — из интернета можно достучаться до роутера (" + render.Esc(d.ExtIP) + ")")
	default:
		extra := ""
		if d.ExtIP != "" {
			extra = " (снаружи виден " + render.Esc(d.ExtIP) + ")"
		}
		doc.Raw("🔓 Адрес: <b>серый</b> — напрямую из интернета не доступен" + extra)
	}
	if d.ClientsKnown {
		doc.Raw(fmt.Sprintf("👥 Устройств в сети: <b>%d</b> (всего известно %d)", d.Online, d.Total))
	} else {
		doc.Raw("👥 Устройства: нет данных")
	}
	if d.MemKnown {
		doc.Raw(fmt.Sprintf("🧠 Память: занято <b>%d%%</b> (%d из %d МБ)", d.MemPct, d.MemUsed, d.MemMB))
	}
	switch f := d.Flash; {
	case f == nil:
		doc.Raw("💾 Флешка: не найдена (Entware не на флешке или не примонтирована)")
	case f.ReadOnly:
		doc.Raw(fmt.Sprintf("💾 Флешка: ⚠️ <b>только чтение</b> (%s, свободно %s) — возможна ошибка файловой системы", render.Esc(f.FS), storage.Human(f.Free)))
	default:
		doc.Raw(fmt.Sprintf("💾 Флешка: ✅ в порядке, свободно <b>%s</b> из %s (%s)", storage.Human(f.Free), storage.Human(f.Total), render.Esc(f.FS)))
	}
	if d.UptimeKnown {
		doc.Raw("⏱ Работает: " + render.Uptime(d.Uptime))
	}
	fw := d.Fw
	if fw == "" {
		fw = "?"
	}
	line := "🏷 Прошивка: " + render.Esc(fw)
	if d.Model != "" {
		line += " · " + render.Esc(d.Model)
	}
	doc.Raw(line + " · rtk " + render.Esc(d.Version))
	return doc.String()
}

func readMem() (usedPct, usedMB, totalMB int, ok bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return
	}
	var total, avail int
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.Atoi(f[1])
		switch f[0] {
		case "MemTotal:":
			total = n
		case "MemAvailable:":
			avail = n
		}
	}
	if total == 0 {
		return
	}
	used := total - avail
	return used * 100 / total, used / 1024, total / 1024, true
}

func readUptime() (float64, bool) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return v, err == nil
}

// optFlash — раздел, на котором лежит /opt (Entware).
func optFlash() *flashInfo {
	ms, err := storage.Mounts()
	if err != nil {
		return nil
	}
	var fi *flashInfo
	for _, m := range ms {
		if m.Dir == "/opt" {
			fi = &flashInfo{Dev: m.Dev, FS: m.FS, Total: m.Total, Free: m.Avail}
		}
	}
	if fi == nil {
		return nil
	}
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) >= 4 && f[1] == "/opt" {
				for _, o := range strings.Split(f[3], ",") {
					if o == "ro" {
						fi.ReadOnly = true
					}
				}
			}
		}
	}
	return fi
}

// collectStatus опрашивает источники параллельно, с общим таймаутом.
func collectStatus(ctx context.Context, env *core.Env) statusData {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d := statusData{Name: env.Cfg.Str("router.name", ""), Version: version}
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	r := keenetic.New()
	run(func() {
		if raw, err := r.Raw("show/internet/status"); err == nil {
			if s := render.ParseInternet(raw); s.HasInternet {
				d.NetKnown, d.NetOK = true, s.Internet
			}
		}
	})
	run(func() {
		wan, _ := detectWANAddr(ctx, env)
		var a netip.Addr
		if wan != "" {
			a, _ = netip.ParseAddr(wan)
		}
		if res, err := ipcheck.Check(ctx, a, env.Cfg.List("ip.services", ipcheck.DefaultServices)); err == nil {
			d.IPKnown, d.IPWhite = true, res.White
			if res.External.IsValid() {
				d.ExtIP = res.External.String()
			}
		}
	})
	run(func() {
		if raw, err := r.Raw("show/ip/hotspot"); err == nil {
			if cl := render.ParseClients(raw); len(cl) > 0 {
				d.ClientsKnown, d.Online, d.Total = true, render.Online(cl), len(cl)
			}
		}
	})
	run(func() {
		if raw, err := r.Raw("show/version"); err == nil {
			v := render.ParseVersion(raw)
			d.Fw, d.Model = v.Fw(), v.Model
		}
	})
	wg.Wait()
	if p, u, t, ok := readMem(); ok {
		d.MemKnown, d.MemPct, d.MemUsed, d.MemMB = true, p, u, t
	}
	d.Flash = optFlash()
	d.Uptime, d.UptimeKnown = readUptime()
	return d
}
