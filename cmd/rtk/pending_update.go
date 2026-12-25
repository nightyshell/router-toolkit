package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
)

var pendingUpdateFile = "/opt/var/lib/rtk/pending-update.json"

type pendingUpdate struct {
	Tag   string `json:"tag"`
	Notes string `json:"notes"`
}

// savePendingNotes — после успешной установки выпуска сохранить короткое описание релиза GitHub,
// чтобы новый демон показал его в уведомлении об обновлении. Пишется только при обновлении.
func savePendingNotes(ctx context.Context, env *core.Env, tag string) {
	notes := ""
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = updNet(cctx, env, true, 20*time.Second, func(hc *http.Client) error {
		r, err := selfupdate.Latest(cctx, hc, updRepo(env))
		if err == nil && strings.TrimPrefix(r.Tag, "v") == strings.TrimPrefix(tag, "v") {
			notes = r.Notes
		}
		return err
	})
	if rs := []rune(notes); len(rs) > 2000 {
		notes = string(rs[:2000])
	}
	b, _ := json.Marshal(pendingUpdate{Tag: tag, Notes: notes})
	if os.MkdirAll(filepath.Dir(pendingUpdateFile), 0o755) != nil {
		return
	}
	if os.WriteFile(pendingUpdateFile+".tmp", append(b, '\n'), 0o600) == nil {
		_ = os.Rename(pendingUpdateFile+".tmp", pendingUpdateFile)
	}
}
