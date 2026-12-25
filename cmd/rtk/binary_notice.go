//go:build !no_tgbot

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/safe"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// lastBinaryPath — отпечаток бинарника, который запускался в прошлый раз (пишется только при изменении).
var lastBinaryPath = "/opt/var/lib/rtk/last-binary.txt"

var lastVersionPath = "/opt/etc/rtk/last-version"

// binaryStamp — «<версия> <первые 8 знаков SHA256 бинарника>».
func binaryStamp() (stamp, short string) {
	exe, err := os.Executable()
	if err != nil {
		return version + " ?", "?"
	}
	f, err := os.Open(exe)
	if err != nil {
		return version + " ?", "?"
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return version + " ?", "?"
	}
	short = hex.EncodeToString(h.Sum(nil))[:8]
	return version + " " + short, short
}

func writeStamp(path, stamp string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", []byte(stamp+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// binaryChanged сравнивает текущий отпечаток с сохранённым и обновляет файл только при отличии.
// changed=false при первом запуске (файла нет) и когда бинарник тот же (файл не переписывается).
func binaryChanged(path, stamp string) (changed bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		_ = writeStamp(path, stamp)
		return false
	}
	if strings.TrimSpace(string(b)) == stamp {
		return false
	}
	_ = writeStamp(path, stamp)
	return true
}

// binaryNoticeWanted — не дублировать: итог самообновления (блокировка rtk-updating) или монитор версий
// (сменилась строка версии) уже сообщат об обновлении.
func binaryNoticeWanted() bool {
	if _, ok, stale := readUpdateLock(); ok || stale {
		return false
	}
	if prev, err := os.ReadFile(lastVersionPath); err == nil {
		if p := strings.TrimSpace(string(prev)); p != "" && p != version {
			return false
		}
	}
	return true
}

// reportBinaryChange — после подключения бота: если бинарник rtk сменился с прошлого запуска, сообщить.
// Если об обновлении уже сообщает итог самообновления (блокировка rtk-updating) или монитор версий
// (сменилась строка версии), второе сообщение не шлём.
func reportBinaryChange(b *tgbot.Bot) {
	stamp, short := binaryStamp()
	if !binaryChanged(lastBinaryPath, stamp) {
		return
	}
	if !binaryNoticeWanted() {
		return
	}
	text := "🔄 rtk обновлён и перезапущен (" + version + ", сборка " + short + ")"
	safe.Go("binary_notice", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for attempt := 0; attempt < 6; attempt++ {
			if err := b.Notify(ctx, text); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
		}
		log.Printf("обновление: не удалось сообщить о смене бинарника в Telegram")
	})
}
