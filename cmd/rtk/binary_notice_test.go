//go:build !no_tgbot

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBinaryChanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lib/last-binary.txt")
	if c, _ := binaryChanged(p, "v1 aaaa"); c {
		t.Fatal("первый запуск — молча")
	}
	if b, _ := os.ReadFile(p); string(b) != "v1 aaaa\n" {
		t.Fatalf("%q", b)
	}
	st, _ := os.Stat(p)
	if c, _ := binaryChanged(p, "v1 aaaa"); c {
		t.Fatal("тот же бинарник — без уведомления")
	}
	st2, _ := os.Stat(p)
	if !st.ModTime().Equal(st2.ModTime()) {
		t.Fatal("файл переписан без изменений")
	}
	if c, prev := binaryChanged(p, "v1 bbbb"); !c || prev != "v1 aaaa" {
		t.Fatal("другой бинарник — уведомить", c, prev)
	}
	if b, _ := os.ReadFile(p); string(b) != "v1 bbbb\n" {
		t.Fatalf("%q", b)
	}
	if _, short := binaryStamp(); len(short) != 8 {
		t.Fatal(short)
	}
}

func TestTransitionText(t *testing.T) {
	if got := transitionText("v0.1.24-dev aaaa1111", "v0.1.25-dev bbbb2222"); got != "с v0.1.24-dev на v0.1.25-dev" {
		t.Fatal(got)
	}
	if got := transitionText("v0.1.25-dev d46c1725", "v0.1.25-dev 72eed993"); got != "с v0.1.25-dev (d46c1725) на v0.1.25-dev (72eed993)" {
		t.Fatal(got)
	}
}

func TestChangelogPrecedence(t *testing.T) {
	gh := changelog("## Что нового\n- Исправлено разбиение USB\n* Новое уведомление", "сборка A|сборка B")
	if len(gh) != 2 || gh[0] != "Исправлено разбиение USB" || gh[1] != "Новое уведомление" {
		t.Fatal(gh)
	}
	old := changeNotes
	defer func() { changeNotes = old }()
	changeNotes = base64.StdEncoding.EncodeToString([]byte("Первое|Второе|Третье"))
	emb := changelog("", embeddedNotes())
	if strings.Join(emb, ",") != "Первое,Второе,Третье" {
		t.Fatal(emb)
	}
	changeNotes = ""
	if l := changelog("", embeddedNotes()); len(l) != 0 {
		t.Fatal(l)
	}
	txt := updateNoticeText("v0.1.25-dev d46c1725", "v0.1.25-dev 72eed993", nil, false)
	if strings.Contains(txt, "Что изменилось") || !strings.Contains(txt, "(72eed993)") {
		t.Fatal(txt)
	}
}

func TestPendingNotesConsumedOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pending-update.json")
	os.WriteFile(p, []byte(`{"tag":"v0.1.26","notes":"- пункт"}`), 0o600)
	if got := takePendingNotes(p, "v0.1.25"); got != "" {
		t.Fatal("чужой тег не должен использоваться", got)
	}
	os.WriteFile(p, []byte(`{"tag":"v0.1.26","notes":"- пункт"}`), 0o600)
	if got := takePendingNotes(p, "v0.1.26"); got != "- пункт" {
		t.Fatal(got)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("файл должен удаляться после чтения")
	}
	if got := takePendingNotes(p, "v0.1.26"); got != "" {
		t.Fatal(got)
	}
}

func TestUpdateNoticeStateAck(t *testing.T) {
	d := t.TempDir()
	old := updateNoticePath
	updateNoticePath = filepath.Join(d, "update-notice.json")
	defer func() { updateNoticePath = old }()
	saveNoticeState(updateNoticeState{Text: "t", Unread: true, Msgs: map[string]int64{"1": 5}})
	ackUpdateNotice()
	s := loadNoticeState()
	if s.Unread || len(s.Msgs) != 0 || s.Text != "t" {
		t.Fatalf("%+v", s)
	}
}
