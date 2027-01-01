//go:build linux

package appcat

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// WatchOpkg следит за базой opkg через inotify (без опроса: горутина спит, пока ничего не происходит).
// Новый или изменённый *.list — пакет поставлен или обновлён. Пока opkg работает, запоминается,
// какое приложение каталога его запустило. Через несколько секунд тишины изменения разбираются.
func WatchOpkg(ctx context.Context, root string, out io.Writer) {
	dir := filepath.Join(root, "opt/lib/opkg/info")
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
	if err != nil {
		return
	}
	defer syscall.Close(fd)
	addWatch := func() bool {
		_, err := syscall.InotifyAddWatch(fd, dir, syscall.IN_CREATE|syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO|syscall.IN_DELETE|syscall.IN_MOVED_FROM)
		return err == nil
	}
	for !addWatch() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
	ReconcileLater(root, out)

	type ev struct {
		name    string
		mask    uint32
		ignored bool
	}
	events := make(chan ev, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := syscall.Read(fd, buf)
			if err != nil {
				if err == syscall.EINTR {
					continue
				}
				close(events)
				return
			}
			for off := 0; off+syscall.SizeofInotifyEvent <= n; {
				raw := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[off]))
				if int(raw.Len) > n-off-syscall.SizeofInotifyEvent {
					break // неполное или повреждённое событие — не выходим за границы буфера
				}
				name := ""
				if raw.Len > 0 {
					b := buf[off+syscall.SizeofInotifyEvent : off+syscall.SizeofInotifyEvent+int(raw.Len)]
					name = strings.TrimRight(string(b), "\x00")
				}
				select {
				case events <- ev{name: name, mask: raw.Mask, ignored: raw.Mask&syscall.IN_IGNORED != 0}:
				default:
				}
				off += syscall.SizeofInotifyEvent + int(raw.Len)
			}
		}
	}()

	changed := map[string]bool{}
	removed := map[string]bool{}
	apps := map[string]bool{}
	var timer *time.Timer
	var tick <-chan time.Time
	sampler := time.NewTicker(time.Hour)
	sampler.Stop()
	defer sampler.Stop()
	sample := func() {
		for id := range RunningOpkgApps() {
			apps[id] = true
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			if e.ignored {
				time.Sleep(time.Second)
				addWatch()
				continue
			}
			if !strings.HasSuffix(e.name, ".list") {
				continue
			}
			pkg := strings.TrimSuffix(e.name, ".list")
			if e.mask&(syscall.IN_DELETE|syscall.IN_MOVED_FROM) != 0 {
				removed[pkg] = true
			} else {
				changed[pkg] = true
				delete(removed, pkg)
			}
			sample()
			sampler.Reset(250 * time.Millisecond)
			if timer == nil {
				timer = time.NewTimer(4 * time.Second)
			} else {
				timer.Reset(4 * time.Second)
			}
			tick = timer.C
		case <-sampler.C:
			// короткое окно после события: поймать opkg, пока он работает
			sample()
		case <-tick:
			tick = nil
			sampler.Stop()
			sample()
			var ch, rm []string
			for p := range changed {
				if removed[p] {
					continue
				}
				ch = append(ch, p)
			}
			for p := range removed {
				if _, err := os.Stat(filepath.Join(dir, p+".list")); err != nil {
					rm = append(rm, p)
				}
			}
			if len(apps) > 0 || len(rm) > 0 {
				log.Printf("opkg: изменения пакетов: %d, удалено: %d, запуск от приложения: %d", len(ch), len(rm), len(apps))
			}
			HandlePkgChanges(root, ch, rm, apps, out)
			changed, removed, apps = map[string]bool{}, map[string]bool{}, map[string]bool{}
		}
	}
}
