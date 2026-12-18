package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
)

// Отметка «демон опрашивает Telegram». Не зависит от тега no_tgbot: её читает rtk setup.
// readyFile — отметка «демон опрашивает Telegram»; по ней rtk setup проверяет запуск.
func readyFile(env *core.Env) string {
	return env.Cfg.Str("state.ready_file", filepath.Join(runDir, "rtk-bot.ready"))
}

func writeReady(env *core.Env, route string) {
	p := readyFile(env)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(route+"\n"), 0o644); err != nil {
		log.Printf("ready-файл %s: %v", p, err)
	}
}

// readReady: маршрут и признак «отметка свежее since» (since нулевое — любая).
func readReady(env *core.Env, since time.Time) (string, bool) {
	p := readyFile(env)
	st, err := os.Stat(p)
	if err != nil || st.ModTime().Before(since) {
		return "", false
	}
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b)), true
}
