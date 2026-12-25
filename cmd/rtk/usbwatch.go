//go:build !no_tgbot

package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/monitor"
	"github.com/nightyshell/router-toolkit/internal/storage"
	"github.com/nightyshell/router-toolkit/internal/usbsnap"
)

func usbProbe() func() monitor.USBState {
	var k storage.KmsgTail
	tr := usbsnap.New(usbStatePath)
	return func() monitor.USBState {
		st := monitor.USBState{Busy: storage.OpRecent() || appcat.Busy() != ""}
		if b, err := os.ReadFile("/proc/mounts"); err == nil {
			st.Mounts = storage.ParseUSBMounts(b)
		}
		st.BrokenApps = brokenUSBApps(appRoot)
		st.Notes = tr.Step(usbLive(appRoot), st.Busy)
		st.IOErr, st.IOErrN = k.Poll()
		return st
	}
}

// brokenUSBApps — приложения каталога (и cloudflared), от которых остались ссылки на пропавший USB.
func brokenUSBApps(root string) []string {
	var r []string
	for _, a := range appcat.Catalog {
		if appcat.BrokenUSB(root, a) {
			r = append(r, a.Name)
		}
	}
	link := filepath.Join(root, appcat.CloudflaredLink)
	if fi, err := os.Lstat(link); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if _, err := os.Stat(link); err != nil {
			r = append(r, "cloudflared")
		}
	}
	return r
}

// usbStatePath — постоянный снимок USB (пишется только при изменениях).
var usbStatePath = "/opt/var/lib/rtk/usb-state.json"

// usbOf — раздел USB, на который указывает ссылка p ("" — не на USB).
func usbOf(p string, parts []usbsnap.Part) (usbsnap.Part, bool) {
	t, err := os.Readlink(p)
	if err != nil {
		return usbsnap.Part{}, false
	}
	for _, pt := range parts {
		if strings.HasPrefix(t, pt.Mount+"/") {
			return pt, true
		}
	}
	if strings.HasPrefix(t, "/tmp/mnt/") { // раздел сейчас не смонтирован
		f := strings.SplitN(strings.TrimPrefix(t, "/tmp/mnt/"), "/", 2)
		return usbsnap.Part{Mount: "/tmp/mnt/" + f[0], UUID: f[0]}, true
	}
	return usbsnap.Part{}, false
}

// usbLive — текущее состояние USB и утилит на нём.
func usbLive(root string) usbsnap.Live {
	var l usbsnap.Live
	l.Disks = usbsnap.Disks()
	l.Parts = usbsnap.Parts("/proc/mounts", "/tmp/mnt")
	add := func(id, name, kind string, paths []string, installed, broken bool) {
		for _, rel := range paths {
			pt, ok := usbOf(filepath.Join(root, rel), l.Parts)
			if !ok {
				continue
			}
			a := usbsnap.App{ID: id, Name: name, Mount: pt.Mount, UUID: pt.UUID, Kind: kind}
			if broken {
				l.Broken = append(l.Broken, a)
			} else if installed {
				l.Apps = append(l.Apps, a)
			}
			return
		}
	}
	for _, a := range appcat.Catalog {
		paths := append(append([]string{}, a.Paths...), a.PreLink...)
		add(a.ID, a.Name, "catalog", paths, appcat.Installed(root, a), appcat.BrokenUSB(root, a))
	}
	link := filepath.Join(root, appcat.CloudflaredLink)
	_, serr := os.Stat(link)
	fi, lerr := os.Lstat(link)
	add("cloudflared", "cloudflared", "cloudflared", []string{appcat.CloudflaredLink}, serr == nil,
		lerr == nil && fi.Mode()&os.ModeSymlink != 0 && serr != nil)
	return l
}
