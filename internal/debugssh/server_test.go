package debugssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func newClientKey(t *testing.T) (ssh.Signer, string) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey()))) + " agent@test"
}

func startTest(t *testing.T) (*Server, string, int) {
	d := t.TempDir()
	hk, err := LoadOrCreateHostKey(filepath.Join(d, "host"))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(d, "host")); st.Mode().Perm() != 0o600 {
		t.Fatalf("ключ хоста: %v", st.Mode())
	}
	hk2, _ := LoadOrCreateHostKey(filepath.Join(d, "host"))
	if ssh.FingerprintSHA256(hk.PublicKey()) != ssh.FingerprintSHA256(hk2.PublicKey()) {
		t.Fatal("ключ хоста должен сохраняться")
	}
	keys := filepath.Join(d, "keys")
	s := &Server{HostKey: hk, KeysPath: keys, Logf: t.Logf}
	port, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, keys, port
}

func dial(port int, signer ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port), &ssh.ClientConfig{User: "root",
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
}

func TestServerExecUploadSFTP(t *testing.T) {
	s, keys, port := startTest(t)
	signer, line := newClientKey(t)
	if _, err := dial(port, signer); err == nil {
		t.Fatal("без ключа в списке вход должен быть запрещён")
	}
	logins := make(chan string, 4)
	s.OnLogin = func(user, fp, src string) { logins <- user + " " + fp }
	if _, added, err := AddKey(keys, line); err != nil || !added {
		t.Fatal(err)
	}
	if st, _ := os.Stat(keys); st.Mode().Perm() != 0o600 {
		t.Fatalf("файл ключей: %v", st.Mode())
	}
	c, err := dial(port, signer)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case l := <-logins:
		if !strings.HasPrefix(l, "root SHA256:") {
			t.Fatalf("уведомление о входе: %v", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("нет уведомления о входе")
	}
	// exec с кодом выхода
	ss, _ := c.NewSession()
	out, err := ss.CombinedOutput("echo hello; exit 3")
	if strings.TrimSpace(string(out)) != "hello" {
		t.Fatalf("вывод: %q", out)
	}
	if ee, ok := err.(*ssh.ExitError); !ok || ee.ExitStatus() != 3 {
		t.Fatalf("код выхода: %v", err)
	}
	// загрузка через cat > файл
	f := filepath.Join(t.TempDir(), "up.bin")
	ss, _ = c.NewSession()
	ss.Stdin = bytes.NewReader([]byte("payload\x00\x01"))
	if err := ss.Run("cat > " + f); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "payload\x00\x01" {
		t.Fatalf("загружено: %q", b)
	}
	// sftp
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	f2 := filepath.Join(t.TempDir(), "sftp.txt")
	w, err := sc.Create(f2)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("via sftp"))
	w.Close()
	sc.Close()
	// у подсистемы sftp должен быть exit-status 0 (иначе scp возвращает 1)
	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"})); !ok {
		t.Fatal("subsystem sftp отклонён")
	}
	ch.CloseWrite()
	gotExit := false
	for r := range reqs {
		if r.Type == "exit-status" {
			gotExit = true
		}
	}
	if !gotExit {
		t.Fatal("нет exit-status у подсистемы sftp")
	}
	if b, _ := os.ReadFile(f2); string(b) != "via sftp" {
		t.Fatalf("sftp: %q", b)
	}
	// PTY
	ss, _ = c.NewSession()
	if err := ss.RequestPty("xterm", 40, 100, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	out, _ = ss.CombinedOutput("tty; echo $TERM")
	if !strings.Contains(string(out), "/dev/pts/") || !strings.Contains(string(out), "xterm") {
		t.Fatalf("pty: %q", out)
	}
	// ssh -L
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		cn, err := ln.Accept()
		if err == nil {
			cn.Write([]byte("fwd-ok"))
			cn.Close()
		}
	}()
	fc, err := c.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(fc)
	if string(b) != "fwd-ok" {
		t.Fatalf("direct-tcpip: %q", b)
	}
	// удалённый ключ перестаёт работать сразу
	k, _ := ParseKey(line)
	RemoveKey(keys, k.Fingerprint)
	if _, err := dial(port, signer); err == nil {
		t.Fatal("удалённый ключ всё ещё пускает")
	}
	// после Close сервер не принимает
	s.Close()
	if _, err := dial(port, signer); err == nil {
		t.Fatal("после закрытия сервер всё ещё принимает")
	}
}

func TestParseKey(t *testing.T) {
	_, line := newClientKey(t)
	k, err := ParseKey("  " + line + "\n")
	if err != nil || k.Comment != "agent@test" || !strings.HasPrefix(k.Fingerprint, "SHA256:") || k.Type != "ssh-ed25519" {
		t.Fatalf("%+v %v", k, err)
	}
	for _, bad := range []string{"", "hello", "-----BEGIN OPENSSH PRIVATE KEY-----", `command="x" ` + line} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q: ожидалась ошибка", bad)
		}
	}
	d := t.TempDir()
	p := filepath.Join(d, "k")
	AddKey(p, line)
	if _, added, _ := AddKey(p, line); added {
		t.Fatal("дубликат добавлен")
	}
	if len(LoadKeys(p)) != 1 {
		t.Fatal(LoadKeys(p))
	}
}

func TestProbeSSH(t *testing.T) {
	_, _, port := startTest(t)
	if err := ProbeSSH(t.Context(), "127.0.0.1", port); err != nil {
		t.Fatal(err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		c, _ := ln.Accept()
		c.Write([]byte("HTTP/1.1 200"))
		c.Close()
	}()
	if err := ProbeSSH(t.Context(), "127.0.0.1", ln.Addr().(*net.TCPAddr).Port); err == nil {
		t.Fatal("не-SSH принят за SSH")
	}
}
