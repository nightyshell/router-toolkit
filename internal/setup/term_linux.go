//go:build linux

package setup

import (
	"bufio"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"os"
	"os/signal"
	"syscall"
	"unsafe"
)

func ioctl(fd uintptr, req uintptr, t *syscall.Termios) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(t)))
	if e != 0 {
		return e
	}
	return nil
}

// ReadSecret читает строку без эха. Если stdin — не терминал (pipe), читает как обычную строку
// и возвращает tty=false, чтобы вызывающий предупредил пользователя.
// При Ctrl-C эхо восстанавливается до выхода.
func ReadSecret(f *os.File, r *bufio.Reader) (s string, tty bool, err error) {
	var old syscall.Termios
	if e := ioctl(f.Fd(), syscall.TCGETS, &old); e != nil {
		line, err := r.ReadString('\n')
		return trimEOL(line), false, errIfEmptyEOF(line, err)
	}
	noecho := old
	noecho.Lflag &^= syscall.ECHO
	if e := ioctl(f.Fd(), syscall.TCSETS, &noecho); e != nil {
		return "", true, e
	}
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		defer safe.Recover("setup/term_linux")
		select {
		case <-sigc:
			ioctl(f.Fd(), syscall.TCSETS, &old)
			os.Stdout.WriteString("\n")
			if OnInterrupt != nil {
				OnInterrupt()
			}
			os.Exit(130)
		case <-done:
		}
	}()
	line, rerr := r.ReadString('\n')
	close(done)
	signal.Stop(sigc)
	ioctl(f.Fd(), syscall.TCSETS, &old)
	os.Stdout.WriteString("\n")
	return trimEOL(line), true, errIfEmptyEOF(line, rerr)
}
