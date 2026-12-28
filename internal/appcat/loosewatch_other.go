//go:build !linux

package appcat

import (
	"context"
	"io"
)

// WatchLooseFiles — только Linux (роутер).
func WatchLooseFiles(ctx context.Context, root string, out io.Writer) { <-ctx.Done() }
