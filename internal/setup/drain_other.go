//go:build !linux

package setup

import "os"

func DrainStdin(*os.File) int { return 0 }
