//go:build !linux

package appcat

import (
	"context"
	"io"
)

// WatchOpkg — только Linux (роутер).
func WatchOpkg(ctx context.Context, root string, out io.Writer) { <-ctx.Done() }
