package selfupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{
		{"v0.1.16-dev", "v0.1.17-dev", true},
		{"v0.1.16-dev", "v0.1.16-dev", false},
		{"v0.1.17-dev", "v0.1.16-dev", false},
		{"v0.1.15-dev", "v0.1.15.1-dev", true},
		{"v0.1.15.1-dev", "v0.1.16-dev", true},
		{"v0.1.9-dev", "v0.1.10-dev", true},
		{"v0.2.0", "v0.1.99", false},
		{"dev", "v0.1.1-dev", true},
		{"v0.1.1", "garbage", false},
	} {
		if got := Newer(c.cur, c.latest); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.cur, c.latest, got)
		}
	}
}

func TestSnippet(t *testing.T) {
	s := Snippet("Предрелиз.\n\n**Исправлено:** `x`\n## Заголовок\n"+strings.Repeat("я", 100), 40)
	if strings.ContainsAny(s, "*`#") || len([]rune(s)) > 41 || !strings.HasPrefix(s, "Предрелиз.\nИсправлено: x") {
		t.Fatal(s)
	}
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

func fakeRelease(t *testing.T, tag, binVer string, badSum bool) (*httptest.Server, string) {
	asset, err := Asset()
	if err != nil {
		t.Skip(err)
	}
	name := "rtk-" + asset + ".gz"
	data := gz([]byte("#!/bin/sh\necho rtk " + binVer + "\n"))
	sum := sha256.Sum256(data)
	hexs := hex.EncodeToString(sum[:])
	if badSum {
		hexs = strings.Repeat("0", 64)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/o/r/releases/download/"+tag+"/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(hexs + "  " + name + "\nabc  other\n"))
	})
	mux.HandleFunc("/o/r/releases/download/"+tag+"/"+name, func(w http.ResponseWriter, _ *http.Request) { w.Write(data) })
	mux.HandleFunc("/repos/o/r/releases", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"tag_name":"draft","draft":true},{"tag_name":"` + tag + `","body":"**Новое**","prerelease":true}]`))
	})
	srv := httptest.NewServer(mux)
	APIBase, SiteBase = srv.URL, srv.URL
	t.Cleanup(srv.Close)
	return srv, name
}

func TestLatest(t *testing.T) {
	fakeRelease(t, "v9.9.9-dev", "v9.9.9-dev", false)
	r, err := Latest(context.Background(), http.DefaultClient, "o/r")
	if err != nil || r.Tag != "v9.9.9-dev" || !r.Prerelease || r.Notes != "**Новое**" {
		t.Fatal(r, err)
	}
}

func TestReplace(t *testing.T) {
	fakeRelease(t, "v9.9.9-dev", "v9.9.9-dev", false)
	dir := t.TempDir()
	bin := filepath.Join(dir, "rtk")
	os.WriteFile(bin, []byte("#!/bin/sh\necho rtk v0.0.1\n"), 0o755)
	var logs []string
	err := Replace(context.Background(), http.DefaultClient, Options{Repo: "o/r", Tag: "v9.9.9-dev", Bin: bin, Log: func(s string) { logs = append(logs, s) }})
	if err != nil {
		t.Fatal(err, logs)
	}
	if b, _ := os.ReadFile(bin); !strings.Contains(string(b), "v9.9.9-dev") {
		t.Fatal(string(b))
	}
	if b, _ := os.ReadFile(BackupPath(bin)); !strings.Contains(string(b), "v0.0.1") {
		t.Fatal("нет копии прежней версии")
	}
	if _, err := os.Stat(bin + ".new"); err == nil {
		t.Fatal("остался .new")
	}
}

func TestReplaceBadSum(t *testing.T) {
	fakeRelease(t, "v9.9.9-dev", "v9.9.9-dev", true)
	dir := t.TempDir()
	bin := filepath.Join(dir, "rtk")
	os.WriteFile(bin, []byte("old"), 0o755)
	err := Replace(context.Background(), http.DefaultClient, Options{Repo: "o/r", Tag: "v9.9.9-dev", Bin: bin})
	if err == nil || !strings.Contains(err.Error(), "контрольная сумма") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); string(b) != "old" {
		t.Fatal("бинарник тронут")
	}
	if _, err := os.Stat(bin + ".new"); err == nil {
		t.Fatal("остался .new")
	}
}

func TestReplaceWrongVersion(t *testing.T) {
	fakeRelease(t, "v9.9.9-dev", "v1.0.0-dev", false)
	dir := t.TempDir()
	bin := filepath.Join(dir, "rtk")
	os.WriteFile(bin, []byte("old"), 0o755)
	err := Replace(context.Background(), http.DefaultClient, Options{Repo: "o/r", Tag: "v9.9.9-dev", Bin: bin})
	if err == nil || !strings.Contains(err.Error(), "сообщает версию") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); string(b) != "old" {
		t.Fatal("бинарник тронут")
	}
}

func TestRestartScriptSyntax(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.sh")
	os.WriteFile(p, []byte(script), 0o755)
	if out, err := exec.Command("/bin/sh", "-n", p).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

// Скрипт на подставных init и pidof: успех → без отката; неудача → откат на .bak и файл итога.
func TestRestartScriptRollback(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rtk")
	os.WriteFile(bin, []byte("NEW"), 0o755)
	os.WriteFile(bin+".bak", []byte("OLD"), 0o755)
	// init: restart «запускает» только если бинарник OLD (имитация неработающей новой версии)
	state := filepath.Join(dir, "running")
	init := filepath.Join(dir, "S99")
	os.WriteFile(init, []byte("#!/bin/sh\nrm -f "+state+"\nif grep -q OLD "+bin+"; then touch "+state+"; fi\n"), 0o755)
	fakeBin := filepath.Join(dir, "bin")
	os.MkdirAll(fakeBin, 0o755)
	os.WriteFile(filepath.Join(fakeBin, "ps"), []byte("#!/bin/sh\necho \"1235 root 1239m S /opt/bin/rtk watchdog\"\n[ -f "+state+" ] && echo \"1234 root 1240m S rtk daemon\"\nexit 0\n"), 0o755)
	sp := filepath.Join(dir, "s.sh")
	os.WriteFile(sp, []byte(script), 0o755)
	res := filepath.Join(dir, "res")
	cmd := exec.Command("/bin/sh", sp, bin, init, "", res, "v9", "0", "4", filepath.Join(dir, "mark"))
	cmd.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if b, _ := os.ReadFile(bin); string(b) != "OLD" {
		t.Fatalf("нет отката: %s", b)
	}
	if b, _ := os.ReadFile(res); !strings.Contains(string(b), "rollback v9") {
		t.Fatalf("нет итога: %q", b)
	}
	// успех: init всегда «запускает» → демон жив до конца окна → без отката
	os.WriteFile(bin, []byte("NEW"), 0o755)
	os.WriteFile(bin+".bak", []byte("OLD"), 0o755)
	os.WriteFile(init, []byte("#!/bin/sh\ntouch "+state+"\n"), 0o755)
	os.Remove(res)
	cmd = exec.Command("/bin/sh", sp, bin, init, "", res, "v9", "0", "4", filepath.Join(dir, "mark"))
	cmd.Env = append(os.Environ(), "PATH="+fakeBin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if b, _ := os.ReadFile(bin); string(b) != "NEW" {
		t.Fatalf("лишний откат: %s", b)
	}
	if _, err := os.Stat(res); err == nil {
		t.Fatal("итог отката при успехе")
	}
}
