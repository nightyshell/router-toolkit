//go:build linux

package setup

import (
	"os"
	"syscall"
	"time"
)

// DrainStdin выбрасывает байты, уже лежащие во входной очереди терминала
// (остатки вставки, ответы терминала), чтобы они не попали в первый вопрос.
// Делается только для терминала: из pipe/файла ничего не выбрасываем.
// Возвращает число выброшенных байт.
func DrainStdin(f *os.File) int {
	var t syscall.Termios
	if ioctl(f.Fd(), syscall.TCGETS, &t) != nil {
		return 0 // не терминал
	}
	fd := int(f.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		return 0
	}
	defer syscall.SetNonblock(fd, false)
	total := 0
	buf := make([]byte, 512)
	deadline := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(deadline) {
		var rfds syscall.FdSet
		rfds.Bits[fd/64] |= 1 << (uint(fd) % 64)
		tv := syscall.Timeval{Usec: 50 * 1000}
		n, err := syscall.Select(fd+1, &rfds, nil, nil, &tv)
		if err != nil || n == 0 {
			break
		}
		k, err := syscall.Read(fd, buf)
		if k > 0 {
			total += k
		}
		if err != nil || k == 0 {
			break
		}
	}
	return total
}
