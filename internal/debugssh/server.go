// Package debugssh — встроенный SSH-сервер для «🛠 Доступ для отладки»: не зависит от того, как на роутере
// настроен dropbear/OpenSSH. Работает только пока открыта отладочная сессия; слушает 127.0.0.1 на случайном
// порту, а наружу его выводят туннели (pinggy TCP, cloudflared, bore) — см. pinggy.go и cmd/rtk/debug.go.
//
// Вход только по публичным ключам из файла authorized_keys (бот: «🔑 Ключи для отладки»). Есть shell/exec
// через /bin/sh (с PTY, если клиент просит), подсистема sftp (scp/sftp) и проброс портов ssh -L (direct-tcpip).
package debugssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Пути по умолчанию.
const (
	HostKeyPath = "/opt/etc/rtk/debug_host_ed25519"
	KeysPath    = "/opt/etc/rtk/debug_authorized_keys"
)

// LoadOrCreateHostKey — ключ хоста (ed25519, создаётся один раз, файл 0600).
func LoadOrCreateHostKey(path string) (ssh.Signer, error) {
	if b, err := os.ReadFile(path); err == nil {
		return ssh.ParsePrivateKey(b)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	blk, err := ssh.MarshalPrivateKey(priv, "rtk-debug")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, pem.EncodeToMemory(blk), 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

// ---------- ключи доступа ----------

// Key — строка authorized_keys.
type Key struct {
	Line        string // как в файле
	Type        string
	Comment     string
	Fingerprint string // SHA256:…
	pub         ssh.PublicKey
}

// ParseKey разбирает одну строку публичного ключа (ssh-ed25519 / ssh-rsa / ecdsa-…).
func ParseKey(line string) (Key, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return Key{}, errors.New("пустой ключ")
	}
	if strings.Contains(line, "PRIVATE KEY") {
		return Key{}, errors.New("это ЗАКРЫТЫЙ ключ — его нельзя никому пересылать; нужен публичный (строка ssh-ed25519 … или ssh-rsa …)")
	}
	pub, comment, opts, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return Key{}, errors.New("не похоже на публичный ключ SSH (ожидается строка «ssh-ed25519 AAAA… комментарий»)")
	}
	if len(opts) > 0 {
		return Key{}, errors.New("опции перед ключом не поддерживаются — пришлите строку, начинающуюся с ssh-ed25519/ssh-rsa")
	}
	if pub.Type() == ssh.KeyAlgoRSA {
		if ck, ok := pub.(ssh.CryptoPublicKey); ok {
			if rk, ok := ck.CryptoPublicKey().(interface{ Size() int }); ok && rk.Size()*8 < 2048 {
				return Key{}, errors.New("RSA-ключ короче 2048 бит не принимается")
			}
		}
	}
	norm := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		norm += " " + comment
	}
	return Key{Line: norm, Type: pub.Type(), Comment: comment, Fingerprint: ssh.FingerprintSHA256(pub), pub: pub}, nil
}

// LoadKeys читает файл ключей (нет файла — пустой список; битые строки пропускаются).
func LoadKeys(path string) []Key {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var r []Key
	for _, ln := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(ln); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if k, err := ParseKey(ln); err == nil {
			r = append(r, k)
		}
	}
	return r
}

// SaveKeys записывает список (0600).
func SaveKeys(path string, keys []Key) error {
	var b strings.Builder
	b.WriteString("# rtk: ключи «🛠 Доступ для отладки» (бот → «🔑 Ключи для отладки»)\n")
	for _, k := range keys {
		b.WriteString(k.Line + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AddKey добавляет ключ (повтор того же ключа — не ошибка, просто без изменений).
func AddKey(path, line string) (Key, bool, error) {
	k, err := ParseKey(line)
	if err != nil {
		return Key{}, false, err
	}
	keys := LoadKeys(path)
	for _, x := range keys {
		if x.Fingerprint == k.Fingerprint {
			return x, false, nil
		}
	}
	return k, true, SaveKeys(path, append(keys, k))
}

// RemoveKey удаляет ключ по отпечатку.
func RemoveKey(path, fp string) error {
	keys := LoadKeys(path)
	out := keys[:0]
	for _, k := range keys {
		if k.Fingerprint != fp {
			out = append(out, k)
		}
	}
	return SaveKeys(path, out)
}

// ---------- сервер ----------

// Server — SSH-сервер отладочной сессии.
type Server struct {
	HostKey  ssh.Signer
	KeysPath string                        // ключи читаются при каждом входе: удалённый в боте ключ сразу перестаёт работать
	Shell    string                        // по умолчанию /bin/sh
	OnLogin  func(user, fp, source string) // успешный вход
	Logf     func(format string, a ...any)

	ln    net.Listener
	mu    sync.Mutex
	conns map[*ssh.ServerConn]bool
	done  bool
}

// Listen начинает слушать 127.0.0.1:<случайный порт>; возвращает порт.
func (s *Server) Listen() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	s.ln = ln
	go func() {
		defer safe.Recover("debugssh/server")
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			safe.Go("server", func() {
				s.ServeConn(c, "через локальный порт (cloudflared ssh://, bore.pub или ssh -L), "+c.RemoteAddr().String())
			})
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// Port — порт локального слушателя (0 — не слушает).
func (s *Server) Port() int {
	if s.ln == nil {
		return 0
	}
	return s.ln.Addr().(*net.TCPAddr).Port
}

// Close останавливает приём и рвёт все соединения.
func (s *Server) Close() {
	s.mu.Lock()
	s.done = true
	conns := s.conns
	s.conns = nil
	s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
	}
	for c := range conns {
		c.Close()
	}
}

func (s *Server) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf(f, a...)
		return
	}
	log.Printf(f, a...)
}

func (s *Server) config(source string) *ssh.ServerConfig {
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			fp := ssh.FingerprintSHA256(key)
			for _, k := range LoadKeys(s.KeysPath) {
				if k.Fingerprint == fp {
					return &ssh.Permissions{Extensions: map[string]string{"fp": fp, "comment": k.Comment}}, nil
				}
			}
			return nil, fmt.Errorf("ключ %s не разрешён", fp)
		},
		ServerVersion: "SSH-2.0-rtk-debug",
		MaxAuthTries:  6,
	}
	cfg.AddHostKey(s.HostKey)
	return cfg
}

// ServeConn обслуживает одно входящее соединение (source — откуда, для журнала и уведомления).
func (s *Server) ServeConn(c net.Conn, source string) {
	c.SetDeadline(time.Now().Add(30 * time.Second)) // на рукопожатие и вход
	sc, chans, reqs, err := ssh.NewServerConn(c, s.config(source))
	if err != nil {
		c.Close()
		if !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "EOF") && !strings.Contains(err.Error(), "reset by peer") {
			s.logf("отладка: отказ во входе (%s): %v", source, err)
		}
		return
	}
	c.SetDeadline(time.Time{})
	s.mu.Lock()
	if s.done {
		s.mu.Unlock()
		sc.Close()
		return
	}
	if s.conns == nil {
		s.conns = map[*ssh.ServerConn]bool{}
	}
	s.conns[sc] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.conns, sc); s.mu.Unlock() }()
	fp := sc.Permissions.Extensions["fp"]
	s.logf("отладка: вход по SSH: пользователь %s, ключ %s %s, %s", sc.User(), fp, sc.Permissions.Extensions["comment"], source)
	if s.OnLogin != nil {
		s.OnLogin(sc.User(), fp, source)
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			ch, rq, err := nc.Accept()
			if err != nil {
				continue
			}
			safe.Go("server", func() { s.session(ch, rq) })
		case "direct-tcpip":
			safe.Go("server", func() { directTCPIP(nc) })
		default:
			nc.Reject(ssh.UnknownChannelType, "не поддерживается")
		}
	}
	s.logf("отладка: SSH-соединение закрыто (%s, ключ %s)", source, fp)
}

type ptyReq struct {
	Term          string
	Cols, Rows    uint32
	Width, Height uint32
	Modes         string
}

type winCh struct {
	Cols, Rows, Width, Height uint32
}

func (s *Server) shell() string {
	if s.Shell != "" {
		return s.Shell
	}
	return "/bin/sh"
}

func baseEnv() []string {
	return []string{
		"PATH=/opt/sbin:/opt/bin:/opt/usr/sbin:/opt/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=/opt/root", "USER=root", "LOGNAME=root", "SHELL=/bin/sh", "LANG=C.UTF-8",
	}
}

func (s *Server) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	env := baseEnv()
	if st, err := os.Stat("/opt/root"); err != nil || !st.IsDir() {
		env[1] = "HOME=/tmp"
	}
	var pr *ptyReq
	var ptmx *os.File
	var win *winCh
	started := false
	for req := range reqs {
		switch req.Type {
		case "env":
			var kv struct{ K, V string }
			if ssh.Unmarshal(req.Payload, &kv) == nil && (kv.K == "TERM" || strings.HasPrefix(kv.K, "LC_") || kv.K == "LANG") {
				env = append(env, kv.K+"="+kv.V)
			}
			req.Reply(true, nil)
		case "pty-req":
			var p ptyReq
			if ssh.Unmarshal(req.Payload, &p) != nil {
				req.Reply(false, nil)
				continue
			}
			pr = &p
			env = append(env, "TERM="+firstNonEmpty(p.Term, "xterm"))
			req.Reply(true, nil)
		case "window-change":
			var w winCh
			if ssh.Unmarshal(req.Payload, &w) == nil {
				if ptmx != nil {
					pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(w.Cols), Rows: uint16(w.Rows)})
				} else {
					win = &w
				}
			}
			if req.WantReply {
				req.Reply(true, nil)
			}
		case "shell", "exec":
			if started {
				req.Reply(false, nil)
				continue
			}
			var cmdline string
			if req.Type == "exec" {
				var x struct{ Cmd string }
				if ssh.Unmarshal(req.Payload, &x) != nil {
					req.Reply(false, nil)
					continue
				}
				cmdline = x.Cmd
			}
			started = true
			req.Reply(true, nil)
			var cmd *exec.Cmd
			if cmdline == "" {
				cmd = exec.Command(s.shell(), "-l")
			} else {
				cmd = exec.Command(s.shell(), "-c", cmdline)
			}
			cmd.Env = env
			cmd.Dir = "/"
			if pr != nil {
				f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(pr.Cols), Rows: uint16(pr.Rows)})
				if err != nil {
					fmt.Fprintf(ch.Stderr(), "rtk: не удалось запустить %s: %v\r\n", s.shell(), err)
					exitStatus(ch, 127)
					return
				}
				ptmx = f
				if win != nil {
					pty.Setsize(ptmx, &pty.Winsize{Cols: uint16(win.Cols), Rows: uint16(win.Rows)})
				}
				go io.Copy(ptmx, ch)
				go func() { defer safe.Recover("debugssh/server"); io.Copy(ch, ptmx) }()
				go func() {
					defer safe.Recover("debugssh/server")
					code := wait(cmd)
					time.Sleep(100 * time.Millisecond) // дочитать вывод
					ptmx.Close()
					exitStatus(ch, code)
					ch.Close()
				}()
			} else {
				cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
				stdin, err := cmd.StdinPipe()
				if err == nil {
					err = cmd.Start()
				}
				if err != nil {
					fmt.Fprintf(ch.Stderr(), "rtk: %v\n", err)
					exitStatus(ch, 127)
					return
				}
				go func() { defer safe.Recover("debugssh/server"); io.Copy(stdin, ch); stdin.Close() }()
				go func() {
					defer safe.Recover("debugssh/server")
					code := wait(cmd)
					exitStatus(ch, code)
					ch.Close()
				}()
			}
		case "subsystem":
			var x struct{ Name string }
			if ssh.Unmarshal(req.Payload, &x) != nil || x.Name != "sftp" || started {
				req.Reply(false, nil)
				continue
			}
			started = true
			req.Reply(true, nil)
			// sftp.Server.Close закрывает поток — оборачиваем, чтобы успеть отправить exit-status (иначе scp вернёт 1).
			srv, err := sftp.NewServer(noClose{ch}, sftp.WithServerWorkingDirectory("/"))
			if err != nil {
				return
			}
			go func() {
				defer safe.Recover("debugssh/server")
				srv.Serve()
				srv.Close()
				exitStatus(ch, 0)
				ch.Close()
			}()
		default:
			if req.WantReply {
				req.Reply(false, nil)
			}
		}
	}
	if ptmx != nil {
		ptmx.Close()
	}
}

func wait(cmd *exec.Cmd) int {
	err := cmd.Wait()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

func exitStatus(ch ssh.Channel, code int) {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(code))
	ch.SendRequest("exit-status", false, b)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// directTCPIP — ssh -L: соединение к адресу в домашней сети/на роутере.
func directTCPIP(nc ssh.NewChannel) {
	var d struct {
		Host     string
		Port     uint32
		OrigHost string
		OrigPort uint32
	}
	if ssh.Unmarshal(nc.ExtraData(), &d) != nil {
		nc.Reject(ssh.ConnectionFailed, "bad request")
		return
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))), 10*time.Second)
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		c.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() { defer safe.Recover("debugssh/server"); io.Copy(ch, c); ch.CloseWrite() }()
	io.Copy(c, ch)
	c.Close()
	ch.Close()
}

type noClose struct{ io.ReadWriter }

func (noClose) Close() error { return nil }
