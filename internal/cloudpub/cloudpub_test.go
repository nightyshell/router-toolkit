package cloudpub

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSecret(t *testing.T) {
	c, err := ParseSecret("  abcdef0123456789\n")
	if err != nil || c.Token != "abcdef0123456789" {
		t.Fatalf("token: %+v %v", c, err)
	}
	c, err = ParseSecret("me@example.com pass word")
	if err != nil || c.Email != "me@example.com" || c.Password != "pass word" || c.Token != "" {
		t.Fatalf("login: %+v %v", c, err)
	}
	for _, bad := range []string{"", "short", "two words", "me@example.com"} {
		if _, err := ParseSecret(bad); err == nil {
			t.Errorf("%q: ожидалась ошибка", bad)
		}
	}
}

func TestTokenTOML(t *testing.T) {
	in := []byte("agent_id = \"x\"\nserver = \"https://cloudpub.ru/\"\n\n[transport]\ntype = \"websocket\"\n")
	out := setTokenTOML(in, "tok\"1")
	if !strings.HasPrefix(string(out), "token = \"tok\\\"1\"\n") {
		t.Fatalf("токен не верхним ключом: %s", out)
	}
	if got := tokenFromTOML(setTokenTOML(out, "new")); got != "new" || strings.Count(string(setTokenTOML(out, "new")), "token") != 1 {
		t.Fatalf("замена токена: %q", got)
	}
	if tokenFromTOML(in) != "" {
		t.Fatal("токена нет")
	}
}

func TestStaleRTK(t *testing.T) {
	ls := "online g1 [rtk] http://127.0.0.1:1 -> https://a.cloudpub.ru:443/\n" +
		"offline g2 [rtk] http://127.0.0.1:2 -> https://b.cloudpub.ru:443/\n" +
		"offline g3 [mine] http://127.0.0.1:3 -> https://c.cloudpub.ru:443/\n" +
		"offline g4 http://127.0.0.1:4 -> https://d.cloudpub.ru:443/\n" +
		"error g5 [rtk] http://127.0.0.1:5 -> x\n"
	got := strings.Join(staleRTK(ls), ",")
	if got != "g2,g5" {
		t.Fatalf("staleRTK = %s", got)
	}
}

func TestMask(t *testing.T) {
	if Mask("abcdefgh1234") != "••••1234" || Mask("ab") != "••••" {
		t.Fatal(Mask("abcdefgh1234"))
	}
}

func mkTar(t *testing.T, name string, body []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write(body)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestInstallFromAndSpace(t *testing.T) {
	d := t.TempDir()
	BinPath = filepath.Join(d, "share", "clo")
	old := freeBytes
	defer func() { freeBytes = old }()
	freeBytes = func(string) (uint64, error) { return 100, nil }
	if err := installFrom(mkTar(t, "clo", []byte("binary"))); err == nil || !strings.Contains(err.Error(), "свободно") {
		t.Fatalf("ожидалась ошибка места: %v", err)
	}
	if Installed() {
		t.Fatal("при нехватке места файл не должен появиться")
	}
	freeBytes = func(string) (uint64, error) { return 1 << 30, nil }
	if err := installFrom(mkTar(t, "./clo", []byte("binary"))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(BinPath); string(b) != "binary" || !Installed() {
		t.Fatal("клиент не записан")
	}
	if err := installFrom(mkTar(t, "other", []byte("x"))); err == nil {
		t.Fatal("архив без clo должен давать ошибку")
	}
}

// fakeClo — сценарий, повторяющий поведение clo в нужных местах (проверено на настоящем клиенте 3.7.1210):
// options создаёт конфиг с agent_id; ls/login проверяют токен/пароль; unpublish пишет guid в журнал.
const fakeClo = `#!/bin/sh
conf=""; while [ $# -gt 0 ]; do case "$1" in -l) shift 2;; -c) conf="$2"; shift 2;; *) break;; esac; done
[ -f "$conf" ] || printf 'agent_id = "a1"\nserver = "https://cloudpub.ru/"\n\n[transport]\ntype = "websocket"\n' > "$conf"
chmod 644 "$conf"
case "$1" in
options) echo "token: ";;
ls) if grep -q '^token = "good-token-123"' "$conf"; then
      echo "offline g-old [rtk] http://127.0.0.1:1 -> https://a.cloudpub.ru:443/"
      echo "online g-live [rtk] http://127.0.0.1:2 -> https://b.cloudpub.ru:443/"
    else echo "Неверный ключ API"; exit 1; fi;;
login) if [ "$CLO_PASSWORD" = "secret pw" ]; then
         { echo 'token = "good-token-123"'; cat "$conf"; } > "$conf.n" && mv "$conf.n" "$conf"; echo "Клиент успешно авторизован"
       else echo "Неверный email или пароль"; exit 1; fi;;
unpublish) echo "$2" >> "$(dirname "$conf")/unpublished";;
esac
`

func setupFake(t *testing.T) string {
	d := t.TempDir()
	BinPath = filepath.Join(d, "clo")
	ConfDir = filepath.Join(d, "etc", "cloudpub")
	CacheDir = filepath.Join(d, "cache")
	os.WriteFile(BinPath, []byte(fakeClo), 0o755)
	return d
}

func TestConnectToken(t *testing.T) {
	setupFake(t)
	ctx := context.Background()
	if _, err := Connect(ctx, Credentials{Token: "bad-token-000"}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("неверный токен: %v", err)
	}
	if _, err := os.Stat(ConfPath()); err == nil {
		t.Fatal("неверный токен не должен попасть в рабочий конфиг")
	}
	tok, err := Connect(ctx, Credentials{Token: "good-token-123"})
	if err != nil || tok != "good-token-123" {
		t.Fatalf("верный токен: %q %v", tok, err)
	}
	st, err := os.Stat(ConfPath())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("конфиг клиента: %v %v", st, err)
	}
	if dst, _ := os.Stat(ConfDir); dst.Mode().Perm() != 0o700 {
		t.Fatalf("каталог конфига: %v", dst.Mode())
	}
	b, _ := os.ReadFile(ConfPath())
	if tokenFromTOML(b) != tok || !strings.Contains(string(b), "agent_id") {
		t.Fatalf("конфиг: %s", b)
	}
	// неверный токен при замене не затирает рабочий
	Connect(ctx, Credentials{Token: "bad-token-000"})
	b, _ = os.ReadFile(ConfPath())
	if tokenFromTOML(b) != "good-token-123" {
		t.Fatal("рабочий токен затёрт")
	}
	for _, f := range []string{"check.toml", "login.toml"} {
		if _, err := os.Stat(filepath.Join(ConfDir, f)); err == nil {
			t.Errorf("%s не удалён", f)
		}
	}
}

func TestConnectLogin(t *testing.T) {
	setupFake(t)
	ctx := context.Background()
	if _, err := Connect(ctx, Credentials{Email: "a@b.c", Password: "wrong"}); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("неверный пароль: %v", err)
	}
	tok, err := Connect(ctx, Credentials{Email: "a@b.c", Password: "secret pw"})
	if err != nil || tok != "good-token-123" {
		t.Fatalf("вход: %q %v", tok, err)
	}
	if _, err := os.Stat(filepath.Join(ConfDir, "login.toml")); err == nil {
		t.Error("login.toml не удалён")
	}
}

func TestPrepare(t *testing.T) {
	setupFake(t)
	ctx := context.Background()
	TokenFunc = func() string { return "" }
	if err := Prepare(ctx); !errors.Is(err, ErrNoToken) {
		t.Fatalf("без токена: %v", err)
	}
	TokenFunc = func() string { return "good-token-123" }
	defer func() { TokenFunc = nil }()
	if err := Prepare(ctx); err != nil { // конфига нет — создаётся из rtk.conf
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(ConfDir, "unpublished"))
	if strings.TrimSpace(string(b)) != "g-old" {
		t.Fatalf("убраны публикации: %q (ожидалась только выключенная rtk)", b)
	}
	TokenFunc = func() string { return "revoked-token" }
	if err := Prepare(ctx); !errors.Is(err, ErrBadToken) {
		t.Fatalf("отозванный токен: %v", err)
	}
}

func TestEnvHidesSecrets(t *testing.T) {
	t.Setenv("CLO_PASSWORD", "leak")
	CacheDir = "/tmp/x"
	for _, kv := range Env() {
		if kv == "CLO_PASSWORD=leak" {
			t.Fatal("пароль из окружения rtk не должен уходить клиенту")
		}
	}
	if !strings.Contains(strings.Join(Env(), "\n"), "XDG_CACHE_HOME=/tmp/x") {
		t.Fatal("журнал клиента должен быть в /tmp")
	}
}

// TestRealClient — с настоящим клиентом и сервером CloudPub (CLO_REAL=<путь к clo>): неверный токен и
// неверный пароль распознаются; без переменной пропускается.
func TestRealClient(t *testing.T) {
	bin := os.Getenv("CLO_REAL")
	if bin == "" {
		t.Skip("CLO_REAL не задан")
	}
	d := t.TempDir()
	BinPath, ConfDir, CacheDir = bin, filepath.Join(d, "etc"), filepath.Join(d, "cache")
	ctx := context.Background()
	if _, err := Connect(ctx, Credentials{Token: "rtk-invalid-token-000"}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("неверный токен: %v", err)
	}
	if _, err := Connect(ctx, Credentials{Email: "nobody-rtk-test@example.invalid", Password: "wrong"}); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("неверный пароль: %v", err)
	}
	if _, err := os.Stat(ConfPath()); err == nil {
		t.Fatal("рабочий конфиг не должен появиться")
	}
}
