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

// WatchLooseFiles следит через inotify за /opt/bin, /opt/sbin и /opt/lib: новые обычные файлы,
// чьё имя начинается как у приложения каталога (awgm-*, z2k-*), переносятся на USB к приложению.
// Без опроса: горутина спит, пока ничего не происходит. Файл берётся после закрытия на запись
// (IN_CLOSE_WRITE) или появления переименованием (IN_MOVED_TO) и короткой паузы.
func WatchLooseFiles(ctx context.Context, root string, out io.Writer) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC)
	if err != nil {
		return
	}
	defer syscall.Close(fd)
	dirs := map[int32]string{}
	addWatch := func(rel string) {
		wd, err := syscall.InotifyAddWatch(fd, filepath.Join(root, rel), syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF)
		if err == nil {
			dirs[int32(wd)] = rel
		}
	}
	for _, d := range looseDirs {
		addWatch(d)
	}
	reconcileLoose(root, out)

	type ev struct {
		wd   int32
		name string
		mask uint32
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
				case events <- ev{wd: raw.Wd, name: name, mask: raw.Mask}:
				default:
				}
				off += syscall.SizeofInotifyEvent + int(raw.Len)
			}
		}
	}()

	pending := map[string]time.Time{} // "dir/name" → когда обработать
	var timer *time.Timer
	var tick <-chan time.Time
	rearm := time.NewTicker(time.Minute) // каталог мог быть пересоздан
	defer rearm.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rearm.C:
			for _, d := range looseDirs {
				watched := false
				for _, r := range dirs {
					if r == d {
						watched = true
					}
				}
				if !watched {
					addWatch(d)
				}
			}
		case e, ok := <-events:
			if !ok {
				return
			}
			rel, known := dirs[e.wd]
			if e.mask&(syscall.IN_IGNORED|syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF) != 0 {
				if known && e.mask&syscall.IN_IGNORED != 0 {
					delete(dirs, e.wd)
				}
				continue
			}
			if !known || e.name == "" || looseOwner(rel, e.name) == "" {
				continue
			}
			pending[rel+"/"+e.name] = time.Now().Add(2 * time.Second)
			if timer == nil {
				timer = time.NewTimer(2 * time.Second)
			} else {
				timer.Reset(2 * time.Second)
			}
			tick = timer.C
		case <-tick:
			tick = nil
			now := time.Now()
			next := time.Duration(0)
			for key, at := range pending {
				if now.Before(at) {
					if d := at.Sub(now); next == 0 || d < next {
						next = d
					}
					continue
				}
				delete(pending, key)
				dir, name := filepath.Split(key)
				dir = strings.TrimSuffix(dir, "/")
				p := filepath.Join(root, key)
				st1, err := os.Lstat(p)
				if err != nil || !st1.Mode().IsRegular() {
					continue
				}
				// файл ещё пишут: подождать, пока размер и время перестанут меняться
				time.Sleep(500 * time.Millisecond)
				st2, err := os.Lstat(p)
				if err != nil || !st2.Mode().IsRegular() {
					continue
				}
				if st1.Size() != st2.Size() || !st1.ModTime().Equal(st2.ModTime()) {
					pending[key] = time.Now().Add(2 * time.Second)
					continue
				}
				before := isLooseLink(root, key)
				HandleLooseFile(root, dir, name, out)
				if !before && isLooseLink(root, key) {
					log.Printf("файлы приложений: %s перенесён на USB", key)
				}
			}
			if len(pending) > 0 {
				if next == 0 {
					next = 2 * time.Second
				}
				timer.Reset(next)
				tick = timer.C
			}
		}
	}
}

func isLooseLink(root, rel string) bool {
	st, err := os.Lstat(filepath.Join(root, rel))
	return err == nil && st.Mode()&os.ModeSymlink != 0
}
