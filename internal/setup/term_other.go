//go:build !linux

package setup

import (
	"bufio"
	"os"
)

// На не-Linux (только для разработки) эхо не отключается.
func ReadSecret(f *os.File, r *bufio.Reader) (string, bool, error) {
	line, err := r.ReadString('\n')
	return trimEOL(line), false, errIfEmptyEOF(line, err)
}
