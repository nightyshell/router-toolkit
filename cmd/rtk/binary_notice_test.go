//go:build !no_tgbot

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBinaryChanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lib/last-binary.txt")
	if binaryChanged(p, "v1 aaaa") {
		t.Fatal("первый запуск — молча")
	}
	if b, _ := os.ReadFile(p); string(b) != "v1 aaaa\n" {
		t.Fatalf("%q", b)
	}
	st, _ := os.Stat(p)
	if binaryChanged(p, "v1 aaaa") {
		t.Fatal("тот же бинарник — без уведомления")
	}
	st2, _ := os.Stat(p)
	if !st.ModTime().Equal(st2.ModTime()) {
		t.Fatal("файл переписан без изменений")
	}
	if !binaryChanged(p, "v1 bbbb") {
		t.Fatal("другой бинарник — уведомить")
	}
	if b, _ := os.ReadFile(p); string(b) != "v1 bbbb\n" {
		t.Fatalf("%q", b)
	}
	if _, short := binaryStamp(); len(short) != 8 {
		t.Fatal(short)
	}
}

func TestBinaryNoticeSuppressed(t *testing.T) {
	d := t.TempDir()
	oldV, oldL := lastVersionPath, updateLockPath
	lastVersionPath = filepath.Join(d, "last-version")
	updateLockPath = filepath.Join(d, "rtk-updating") // не зависеть от блокировок, оставленных другими тестами
	defer func() { lastVersionPath, updateLockPath = oldV, oldL }()
	if !binaryNoticeWanted() {
		t.Fatal("без других сообщений — уведомлять")
	}
	os.WriteFile(lastVersionPath, []byte(version+"\n"), 0o644)
	if !binaryNoticeWanted() {
		t.Fatal("та же версия — уведомлять")
	}
	os.WriteFile(lastVersionPath, []byte("v0.0.1\n"), 0o644)
	if binaryNoticeWanted() {
		t.Fatal("монитор версий сообщит сам")
	}
}
