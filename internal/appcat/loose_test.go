package appcat

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLooseFileMoveUpdateAndCandidates(t *testing.T) {
	root := setupRoot(t, []fakePkg{
		{"awg-manager", "", []string{"opt/bin/awg-manager", "opt/bin/awgm-fpc"}},
	})
	dir := usbApp(t, root, "awg-manager")
	// awgm-fpc — часть самого приложения: уже ссылка, не трогаем
	_ = os.WriteFile(filepath.Join(dir, "opt/bin/awgm-fpc"), []byte("fpc"), 0o755)
	_ = os.Symlink(filepath.Join(dir, "opt/bin/awgm-fpc"), filepath.Join(root, "opt/bin/awgm-fpc"))
	fakeProc(t, nil)

	p := filepath.Join(root, "opt/bin/awgm-wg-obfuscator-phobos")
	if err := os.WriteFile(p, []byte("phobos-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	// чужой файл не по шаблону
	_ = os.WriteFile(filepath.Join(root, "opt/bin/other-tool"), []byte("x"), 0o755)

	got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager")))
	if len(got) != 1 || got[0] != "opt/bin/awgm-wg-obfuscator-phobos" {
		t.Fatalf("кандидаты: %v", got)
	}
	if _, err := MoveLaterCandidates(root, mustApp(t, "awg-manager"), got, nil); err != nil {
		t.Fatal(err)
	}
	if !isLinkTo(t, p, dir) {
		t.Fatal("phobos не перенесён")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "opt/bin/awgm-wg-obfuscator-phobos")); string(b) != "phobos-v1" {
		t.Fatalf("на USB: %q", b)
	}
	m, _ := LoadManifest(root, "awg-manager")
	if !inSet(m.LaterLoose, "opt/bin/awgm-wg-obfuscator-phobos") || !inSet(m.LaterFiles, "opt/bin/awgm-wg-obfuscator-phobos") {
		t.Fatalf("манифест: loose=%v files=%v", m.LaterLoose, m.LaterFiles)
	}
	if got := candNames(ExistingLaterCandidates(root, mustApp(t, "awg-manager"))); len(got) != 0 {
		t.Fatalf("после переноса кандидаты: %v", got)
	}
	if st, _ := os.Lstat(filepath.Join(root, "opt/bin/other-tool")); st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("чужой файл перенесён")
	}

	// обновление: AWGM заменил ссылку новым обычным файлом
	_ = os.Remove(p)
	_ = os.WriteFile(p, []byte("phobos-v2"), 0o755)
	HandleLooseFile(root, "opt/bin", "awgm-wg-obfuscator-phobos", nil)
	if !isLinkTo(t, p, dir) {
		t.Fatal("после обновления phobos не перенесён снова")
	}
	if b, _ := os.ReadFile(p); string(b) != "phobos-v2" {
		t.Fatalf("через ссылку читается %q", b)
	}

	// перезапуск демона: файл снова обычный — reconcile переносит
	_ = os.Remove(p)
	_ = os.WriteFile(p, []byte("phobos-v3"), 0o755)
	ReconcileLater(root, nil)
	if !isLinkTo(t, p, dir) {
		t.Fatal("reconcile не перенёс обновлённый phobos")
	}

	// удаление приложения: ссылка убирается
	_ = os.RemoveAll(dir) // удаление приложения сначала стирает его каталог на USB
	RemoveLaterPkgs(nil, root, mustApp(t, "awg-manager"), nil)
	if _, err := os.Lstat(p); err == nil {
		t.Fatal("после удаления приложения ссылка на phobos осталась")
	}
}

func TestLooseFileWatcher(t *testing.T) {
	root := setupRoot(t, []fakePkg{{"awg-manager", "", []string{"opt/bin/awg-manager"}}})
	dir := usbApp(t, root, "awg-manager")
	fakeProc(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { WatchLooseFiles(ctx, root, nil); close(done) }()
	time.Sleep(300 * time.Millisecond)
	p := filepath.Join(root, "opt/bin/awgm-wg-obfuscator-phobos")
	f, _ := os.Create(p)
	_, _ = f.Write([]byte("part1"))
	time.Sleep(200 * time.Millisecond)
	_, _ = f.Write([]byte("part2"))
	_ = f.Close()
	_ = os.Chmod(p, 0o755)
	deadline := time.Now().Add(10 * time.Second)
	for !isLinkTo(t, p, dir) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if !isLinkTo(t, p, dir) {
		t.Fatal("наблюдатель не перенёс новый файл")
	}
	if b, _ := os.ReadFile(p); string(b) != "part1part2" {
		t.Fatalf("перенесён недописанный файл: %q", b)
	}
	cancel()
	<-done
}
