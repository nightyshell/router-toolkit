//go:build !no_tgbot

package main

import (
	"os"
	"path/filepath"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/monitor"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

func usbProbe() func() monitor.USBState {
	var k storage.KmsgTail
	return func() monitor.USBState {
		st := monitor.USBState{Busy: storage.OpRecent() || appcat.Busy() != ""}
		if b, err := os.ReadFile("/proc/mounts"); err == nil {
			st.Mounts = storage.ParseUSBMounts(b)
		}
		st.BrokenApps = brokenUSBApps(appRoot)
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
