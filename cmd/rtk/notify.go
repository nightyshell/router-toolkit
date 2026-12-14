//go:build !no_tgbot

package main

import (
	"context"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/monitor"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
	"github.com/nightyshell/router-toolkit/internal/storage"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// startMonitor запускает фоновые уведомления (раз в notify.interval, по умолчанию 60 с).
// Выключается ключом notify.enabled = false; отдельные виды — notify.<вид> = false.
func startMonitor(ctx context.Context, env *core.Env, b *tgbot.Bot) {
	if !env.Cfg.Bool("notify.enabled", true) {
		return
	}
	probes := monitor.Probes{
		Hosts: func(context.Context) ([]monitor.Host, error) {
			cl, err := hotspotClients()
			if err != nil {
				return nil, err
			}
			var out []monitor.Host
			for _, c := range cl {
				out = append(out, monitor.Host{MAC: c.MAC, Name: c.Name, IP: c.IP, Wifi: c.Wifi, Info: render.ClientNotice(c)})
			}
			return out, nil
		},
		Internet: func(context.Context) (bool, bool) {
			raw, err := keenetic.New().Raw("show/internet/status")
			if err != nil {
				return false, false
			}
			s := render.ParseInternet(raw)
			return s.Internet, s.HasInternet
		},
		Mem: func() (int, bool) {
			p, _, _, ok := readMem()
			return p, ok
		},
		Disk: func() (int, int, bool) {
			f := optFlash()
			if f == nil || f.Total == 0 {
				return 0, 0, false
			}
			return int(f.Free >> 20), int(f.Total >> 20), true
		},
		Storage: func() []monitor.Problem {
			var out []monitor.Problem
			for _, f := range storage.ScanKernelLog("") {
				if f.Severity == storage.Info {
					continue
				}
				out = append(out, monitor.Problem{Key: f.Code, Text: f.Text, Evidence: f.Evidence})
			}
			return out
		},
	}
	probes.Release = updReleaseProbe(env)
	probes.Newer = selfupdate.Newer
	m := monitor.New(probes, monitor.Options{
		Enabled:     func(kind string) bool { return env.Cfg.Bool("notify."+kind, true) },
		Quiet:       func() string { return env.Cfg.Str("notify.quiet", "") },
		KnownFile:   env.Cfg.Str("state.known_file", "/opt/etc/rtk/known-macs.txt"),
		VersionFile: env.Cfg.Str("state.version_file", "/opt/etc/rtk/last-version"),
		ReleaseFile: env.Cfg.Str("state.release_file", "/opt/etc/rtk/last-release"),
		Version:     version,
	})
	interval := env.Cfg.Dur("notify.interval", 60*time.Second)
	go func() {
		defer safe.Recover("rtk/notify")
		// первые минуты даём боту подключиться к Telegram
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Second):
		}
		// Откат после неудачного самообновления: сообщить один раз.
		if r := selfupdate.TakeResult(updDir()); r != "" {
			_ = b.Notify(ctx, "⚠️ <b>Обновление rtk не удалось</b>\nНовая версия ("+strings.TrimPrefix(r, "rollback ")+
				") не запустилась, возвращена прежняя: "+version+". Журнал: "+selfupdate.LogFile(updDir()))
		}
		log.Printf("notify: монитор запущен, период %v", interval)
		m.RunEvents(ctx, interval, func(ctx context.Context, e monitor.Event) error {
			if e.Kind == monitor.KindNew && e.MAC != "" {
				return b.NotifyClient(ctx, e.Text, e.MAC)
			}
			return b.Notify(ctx, e.Text)
		})
	}()
}
