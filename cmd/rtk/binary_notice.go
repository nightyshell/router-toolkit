//go:build !no_tgbot

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/safe"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
)

// Единое уведомление об обновлении rtk (любым способом: кнопка «Обновить», self-update, ручная замена бинарника).
// Источник — отпечаток бинарника last-binary.txt («<версия> <первые 8 знаков SHA256>»), пишется только при изменении.
// Состояние уведомления (текст, прочитано ли, id сообщений) — update-notice.json, пишется только при обновлении
// или нажатии «✅ ОК». Описание релиза GitHub самообновление сохраняет в pending-update.json до перезапуска.

var lastBinaryPath = "/opt/var/lib/rtk/last-binary.txt"

var updateNoticePath = "/opt/var/lib/rtk/update-notice.json"

// changeNotes — короткий список изменений сборки, задаётся при сборке: base64 строк, разделённых «|»
// (scripts/build.sh). Пусто — список не показывается.
var changeNotes = ""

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

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func writeStamp(path, stamp string) error { return writeAtomic(path, []byte(stamp+"\n")) }

// binaryChanged сравнивает текущий отпечаток с сохранённым и обновляет файл только при отличии.
// changed=false при первом запуске (файла нет) и когда бинарник тот же (файл не переписывается).
// prev — отпечаток прошлого запуска.
func binaryChanged(path, stamp string) (changed bool, prev string) {
	b, err := os.ReadFile(path)
	if err != nil {
		_ = writeStamp(path, stamp)
		return false, ""
	}
	prev = strings.TrimSpace(string(b))
	if prev == stamp {
		return false, prev
	}
	_ = writeStamp(path, stamp)
	return true, prev
}

func splitStamp(s string) (ver, hash string) {
	ver, hash, _ = strings.Cut(strings.TrimSpace(s), " ")
	return ver, hash
}

// transitionText — «с A на B»; если версии совпадают (dev-сборки) — с короткими хешами.
func transitionText(prev, cur string) string {
	pv, ph := splitStamp(prev)
	cv, ch := splitStamp(cur)
	if pv == "" {
		return "установлена " + cv
	}
	if pv == cv {
		if ph != "" && ch != "" {
			return "с " + pv + " (" + ph + ") на " + cv + " (" + ch + ")"
		}
		return "переустановлена " + cv
	}
	return "с " + pv + " на " + cv
}

// takePendingNotes — описание релиза, сохранённое самообновлением; файл удаляется (используется один раз).
// Годится, только если тег совпадает с текущей версией (иначе был откат или ручная замена).
func takePendingNotes(path, curVer string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_ = os.Remove(path)
	var p pendingUpdate
	if json.Unmarshal(b, &p) != nil {
		return ""
	}
	if strings.TrimPrefix(p.Tag, "v") != strings.TrimPrefix(curVer, "v") {
		return ""
	}
	return p.Notes
}

// changeLines — до 5 коротких пунктов списка изменений из описания релиза или заметок сборки.
func changeLines(notes string) []string {
	r := strings.NewReplacer("**", "", "`", "", "__", "", "\r", "")
	var out []string
	for _, l := range strings.Split(r.Replace(notes), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") {
			continue // заголовки описания релиза
		}
		l = strings.TrimSpace(strings.TrimLeft(l, "-*•"))
		if l == "" || strings.HasPrefix(l, "<!--") {
			continue
		}
		if rs := []rune(l); len(rs) > 120 {
			l = string(rs[:119]) + "…"
		}
		out = append(out, l)
		if len(out) == 5 {
			break
		}
	}
	return out
}

func embeddedNotes() string {
	s := strings.TrimSpace(changeNotes)
	if s == "" {
		return ""
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		s = string(b)
	}
	return strings.ReplaceAll(s, "|", "\n")
}

// changelog — приоритет: описание релиза GitHub (самообновление) → заметки сборки → ничего.
func changelog(pending, embedded string) []string {
	if l := changeLines(pending); len(l) > 0 {
		return l
	}
	return changeLines(embedded)
}

// updateNoticeText — текст уведомления (HTML).
func updateNoticeText(prev, cur string, lines []string, failed bool) string {
	var sb strings.Builder
	if failed {
		sb.WriteString("⚠️ <b>Обновление не удалось</b>\n")
	} else {
		sb.WriteString("🔄 <b>rtk обновлён и перезапущен</b>\n")
	}
	sb.WriteString(html.EscapeString(transitionText(prev, cur)))
	if len(lines) > 0 && !failed {
		sb.WriteString("\n\n<b>Что изменилось:</b>")
		for _, l := range lines {
			sb.WriteString("\n• " + html.EscapeString(l))
		}
	}
	return sb.String()
}

type updateNoticeState struct {
	Text   string           `json:"text"`
	Unread bool             `json:"unread"`
	Msgs   map[string]int64 `json:"msgs,omitempty"`
}

func loadNoticeState() updateNoticeState {
	var s updateNoticeState
	if b, err := os.ReadFile(updateNoticePath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveNoticeState(s updateNoticeState) {
	b, _ := json.Marshal(s)
	if err := writeAtomic(updateNoticePath, append(b, '\n')); err != nil {
		log.Printf("обновление: состояние уведомления не записано: %v", err)
	}
}

func ackUpdateNotice() {
	s := loadNoticeState()
	if !s.Unread && len(s.Msgs) == 0 {
		return
	}
	s.Unread, s.Msgs = false, nil
	saveNoticeState(s)
}

// startupUpdate — после подключения бота: вернуть прошлое уведомление в историю, а если бинарник сменился —
// показать единое уведомление об обновлении (одно сообщение на чат, с кнопкой «✅ ОК»).
func startupUpdate(b *tgbot.Bot) {
	tgbot.SetUpdateAckHook(ackUpdateNotice)
	l, ok, stale := readUpdateLock()
	rollback := selfupdate.TakeResult(updDir())
	if stale {
		log.Printf("обновление: брошенная блокировка (старше %v) удалена", updateLockMax)
	}
	stamp, _ := binaryStamp()
	changed, prev := binaryChanged(lastBinaryPath, stamp)
	pending := takePendingNotes(pendingUpdateFile, version)
	st := loadNoticeState()
	if !changed {
		if ok || stale {
			clearUpdateLock()
		}
		b.RestoreUpdateNotice(st.Text, st.Unread)
		return
	}
	failed := rollback != "" || (ok && l.To != "" && !sameVer(l.To, version))
	if ok && l.From != "" && !failed {
		// самообновление знает исходную версию; хеш берём из прошлого отпечатка
		_, ph := splitStamp(prev)
		prev = l.From + " " + ph
	}
	if ok || stale {
		clearUpdateLock()
	}
	text := updateNoticeText(prev, stamp, changelog(pending, embeddedNotes()), failed)
	var prevMsgs map[int64]int64
	if st.Unread {
		prevMsgs = map[int64]int64{}
		for k, v := range st.Msgs {
			if c, err := strconv.ParseInt(k, 10, 64); err == nil {
				prevMsgs[c] = v
			}
		}
	}
	st = updateNoticeState{Text: text, Unread: true}
	saveNoticeState(st)
	var reuseChat, reuseMsg int64
	if ok {
		reuseChat, reuseMsg = l.Chat, l.Msg
	}
	safe.Go("update_notice", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		for attempt := 0; attempt < 6; attempt++ {
			ids, err := b.PostUpdateNotice(ctx, text, prevMsgs, reuseChat, reuseMsg)
			if err == nil {
				cur := loadNoticeState()
				if cur.Unread && cur.Text == text {
					cur.Msgs = map[string]int64{}
					for c, m := range ids {
						if m > 0 {
							cur.Msgs[strconv.FormatInt(c, 10)] = m
						}
					}
					saveNoticeState(cur)
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
		}
		log.Printf("обновление: не удалось отправить уведомление об обновлении в Telegram")
	})
}
