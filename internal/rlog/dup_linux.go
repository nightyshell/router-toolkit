package rlog

import (
	"os"
	"syscall"
)

// redirectStdio: stdout и stderr процесса → файл журнала.
func redirectStdio(f *os.File) {
	_ = syscall.Dup3(int(f.Fd()), 1, 0)
	_ = syscall.Dup3(int(f.Fd()), 2, 0)
}
