package main

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

// Карточки «📊 Статус»: Системный монитор, Монитор трафика, Монитор Wi-Fi. Только GET /rci/show/...
// Скорости считаются по разнице счётчиков двух замеров (rxbytes/txbytes): прошлый замер хранится в памяти,
// если он старше monFresh — делается свежая пара с паузой monGap.

const (
	monGap   = 3 * time.Second
	monFresh = 30 * time.Second
)

var (
	monMu       sync.Mutex
	monHosts    []render.HostT
	monHostsAt  time.Time
	monIfPrev   = map[string]render.IfStat{}
	monIfPrevAt = map[string]time.Time{}
	monIfRate   = map[string]render.IfStat{} // последняя посчитанная скорость (для повторного открытия в ту же секунду)
)

// rciGetter — для тестов.
var rciRaw = func(path string) ([]byte, error) { return keenetic.New().Raw(path) }

func rciMany(paths ...string) map[string][]byte {
	out := make(map[string][]byte, len(paths))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range paths {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b, err := rciRaw(p); err == nil {
				mu.Lock()
				out[p] = b
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

func ifStat(id string) (render.IfStat, bool) {
	raw, err := rciRaw("show/interface/stat?name=" + url.QueryEscape(id))
	if err != nil {
		return render.IfStat{}, false
	}
	return render.ParseIfStat(raw)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// connStats — счётчики и скорости подключённых интернет-интерфейсов.
func connStats(ctx context.Context, conns []render.Conn) map[string]render.IfStat {
	out := map[string]render.IfStat{}
	var need []string
	now := time.Now()
	for _, c := range conns {
		if !c.Up {
			continue
		}
		st, ok := ifStat(c.ID)
		if !ok {
			continue
		}
		monMu.Lock()
		p, has := monIfPrev[c.ID]
		at := monIfPrevAt[c.ID]
		last, hasLast := monIfRate[c.ID]
		age := now.Sub(at)
		if age >= time.Second || !has {
			monIfPrev[c.ID], monIfPrevAt[c.ID] = st, now
		}
		monMu.Unlock()
		switch {
		case st.HasRate:
		case has && age < time.Second && hasLast: // только что считали
			st.RxBps, st.TxBps, st.HasRate = last.RxBps, last.TxBps, true
		case has && age >= time.Second && age <= monFresh && st.RxBytes >= p.RxBytes:
			dt := age.Seconds()
			st.RxBps, st.TxBps, st.HasRate = (st.RxBytes-p.RxBytes)*8/dt, (st.TxBytes-p.TxBytes)*8/dt, true
		default:
			need = append(need, c.ID)
		}
		if st.HasRate {
			monMu.Lock()
			monIfRate[c.ID] = st
			monMu.Unlock()
		}
		out[c.ID] = st
	}
	if len(need) > 0 && sleepCtx(ctx, monGap) {
		for _, id := range need {
			if st2, ok := ifStat(id); ok {
				p := out[id]
				dt := monGap.Seconds()
				if st2.RxBytes >= p.RxBytes {
					st2.RxBps, st2.TxBps, st2.HasRate = (st2.RxBytes-p.RxBytes)*8/dt, (st2.TxBytes-p.TxBytes)*8/dt, true
				}
				monMu.Lock()
				monIfPrev[id], monIfPrevAt[id] = st2, time.Now()
				if st2.HasRate {
					monIfRate[id] = st2
				}
				monMu.Unlock()
				out[id] = st2
			}
		}
	}
	return out
}

func flashLine() string {
	f := optFlash()
	if f == nil {
		return ""
	}
	if f.ReadOnly {
		return "💾 Накопитель Entware: ⚠️ <b>только чтение</b> (" + render.Esc(f.FS) + ")"
	}
	pct := 0.0
	if f.Total > 0 {
		pct = float64(f.Total-f.Free) * 100 / float64(f.Total)
	}
	return "💾 Накопитель Entware: <code>" + render.Bar(pct, 10) + "</code> свободно <b>" + storage.Human(f.Free) + "</b> из " + storage.Human(f.Total)
}

// monitorCard — карточка page (sys|traf|wifi).
func monitorCard(ctx context.Context, env *core.Env, page, mode string, limit int) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch page {
	case "sys":
		r := rciMany("show/system", "show/version", "show/interface", "show/internet/status", "show/ip/hotspot")
		if len(r) == 0 {
			return "", false, errors.New("RCI роутера не отвечает")
		}
		d := render.SysMonData{System: r["show/system"], Version: r["show/version"], Ifaces: r["show/interface"],
			Internet: r["show/internet/status"], Hotspot: r["show/ip/hotspot"], Now: time.Now().Format("02.01.2006 15:04:05"), Flash: flashLine()}
		d.IfStats = connStats(ctx, render.ParseConns(d.Ifaces))
		return render.SysMonitor(d), false, nil
	case "traf":
		r := rciMany("show/ip/hotspot", "show/interface")
		raw, ok := r["show/ip/hotspot"]
		if !ok {
			return "", false, errors.New("список устройств (show/ip/hotspot) недоступен")
		}
		cur, now := render.ParseHostsT(raw), time.Now()
		d := render.TrafficData{Cur: cur, Mode: mode, Limit: limit, Conns: render.ParseConns(r["show/interface"])}
		if mode != "v" {
			monMu.Lock()
			prev, at := monHosts, monHostsAt
			monMu.Unlock()
			if dt := now.Sub(at); prev != nil && dt >= 2*time.Second && dt <= monFresh {
				d.Prev, d.DT = prev, dt.Seconds()
			} else if sleepCtx(ctx, monGap) {
				if raw2, err := rciRaw("show/ip/hotspot"); err == nil {
					d.Prev, d.Cur, d.DT = cur, render.ParseHostsT(raw2), time.Since(now).Seconds()
					now = time.Now()
				}
			}
			monMu.Lock()
			monHosts, monHostsAt = d.Cur, now
			monMu.Unlock()
			d.IfStats = connStats(ctx, d.Conns)
		} else {
			d.IfStats = map[string]render.IfStat{}
			for _, c := range d.Conns {
				if st, ok := ifStat(c.ID); ok && c.Up {
					d.IfStats[c.ID] = st
				}
			}
		}
		t, more := render.TrafficMonitor(d)
		return t, more, nil
	case "wifi":
		r := rciMany("show/interface", "show/associations", "show/ip/hotspot")
		if _, ok := r["show/interface"]; !ok {
			return "", false, errors.New("RCI роутера не отвечает")
		}
		t, more := render.WifiMonitor(render.WifiData{Ifaces: r["show/interface"], Assoc: r["show/associations"], Hotspot: r["show/ip/hotspot"], Limit: limit})
		return t, more, nil
	}
	return "", false, errors.New("неизвестная карточка")
}
