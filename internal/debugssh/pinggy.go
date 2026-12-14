package debugssh

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"net"
	"regexp"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Exposure — внешний адрес отладочного SSH.
type Exposure struct {
	Name string // pinggy | bore.pub | cloudflared
	Host string
	Port int // 0 — подключение через ProxyCommand (cloudflared)
	Done <-chan struct{}
	stop func()
}

// Stop закрывает внешний адрес.
func (e *Exposure) Stop() {
	if e != nil && e.stop != nil {
		e.stop()
	}
}

// Alive — адрес ещё работает.
func (e *Exposure) Alive() bool {
	if e == nil || e.Done == nil {
		return false
	}
	select {
	case <-e.Done:
		return false
	default:
		return true
	}
}

// PinggyAddr — сервер pinggy (TCP-режим: пользователь «tcp», порт 443 — проходит почти везде).
var PinggyAddr = "free.pinggy.io:443"

var tcpURL = regexp.MustCompile(`tcp://([a-z0-9.-]+\.[a-z]{2,}):([0-9]{2,5})`)

// Dial — как подключаться к сервисам туннелей (подменяется: резолвер с DoH, тесты).
var Dial = func(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 20 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

// StartPinggy — встроенный SSH-клиент делает remote forward в TCP-режиме pinggy (бесплатно, без регистрации,
// туннель живёт 60 минут — потом нужен новый, адрес сменится). Входящие соединения обслуживает srv напрямую,
// без локального TCP: так виден настоящий адрес подключившегося.
func StartPinggy(ctx context.Context, srv *Server) (*Exposure, error) {
	conn, err := Dial(ctx, PinggyAddr)
	if err != nil {
		return nil, fmt.Errorf("pinggy: %w", err)
	}
	kbd := ssh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) { return nil, nil })
	cfg := &ssh.ClientConfig{User: "tcp", Auth: []ssh.AuthMethod{kbd, ssh.Password("")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second}
	conn.SetDeadline(time.Now().Add(40 * time.Second))
	cc, chans, reqs, err := ssh.NewClientConn(conn, PinggyAddr, cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("pinggy: %w", err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	fwd := client.HandleChannelOpen("forwarded-tcpip")
	ok, _, err := client.SendRequest("tcpip-forward", true, ssh.Marshal(struct {
		Addr string
		Port uint32
	}{"localhost", 0}))
	if err != nil || !ok {
		client.Close()
		return nil, fmt.Errorf("pinggy: сервис не принял проброс порта (%v)", err)
	}
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("pinggy: %w", err)
	}
	out, _ := sess.StdoutPipe()
	sess.Stdin = nil
	if err := sess.Shell(); err != nil {
		client.Close()
		return nil, fmt.Errorf("pinggy: %w", err)
	}
	conn.SetDeadline(time.Time{})
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { client.Close() }) }
	go func() { defer safe.Recover("debugssh/pinggy"); client.Wait(); close(done) }()
	go func() {
		defer safe.Recover("debugssh/pinggy")
		for nc := range fwd {
			var p struct {
				Addr     string
				Port     uint32
				OrigAddr string
				OrigPort uint32
			}
			ssh.Unmarshal(nc.ExtraData(), &p)
			ch, rq, err := nc.Accept()
			if err != nil {
				continue
			}
			go ssh.DiscardRequests(rq)
			src := net.JoinHostPort(p.OrigAddr, strconv.Itoa(int(p.OrigPort)))
			safe.Go("pinggy", func() {
				srv.ServeConn(&chanConn{Channel: ch, remote: src}, "через pinggy (TCP), адрес выхода "+src)
			})
		}
	}()
	go func() {
		defer safe.Recover("debugssh/pinggy") // keepalive: обрыв, который TCP сам не замечает
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				r := make(chan error, 1)
				go func() {
					defer safe.Recover("debugssh/pinggy")
					_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
					r <- err
				}()
				select {
				case err := <-r:
					if err != nil {
						stop()
					}
				case <-time.After(20 * time.Second):
					stop()
				}
			}
		}
	}()
	urlc := make(chan [2]string, 1)
	go func() {
		defer safe.Recover("debugssh/pinggy")
		sc := bufio.NewScanner(out)
		sent := false
		for sc.Scan() {
			if m := tcpURL.FindStringSubmatch(sc.Text()); m != nil && !sent {
				sent = true
				urlc <- [2]string{m[1], m[2]}
			}
		}
	}()
	select {
	case u := <-urlc:
		port, _ := strconv.Atoi(u[1])
		return &Exposure{Name: "pinggy", Host: u[0], Port: port, Done: done, stop: stop}, nil
	case <-done:
		return nil, errors.New("pinggy: соединение закрылось, адрес не получен")
	case <-time.After(40 * time.Second):
		stop()
		return nil, errors.New("pinggy: адрес не получен за 40 с")
	case <-ctx.Done():
		stop()
		return nil, ctx.Err()
	}
}

// chanConn — SSH-канал как net.Conn (для ServeConn).
type chanConn struct {
	ssh.Channel
	remote string
}

type strAddr string

func (a strAddr) Network() string { return "tcp" }
func (a strAddr) String() string  { return string(a) }

func (c *chanConn) LocalAddr() net.Addr              { return strAddr("pinggy") }
func (c *chanConn) RemoteAddr() net.Addr             { return strAddr(c.remote) }
func (c *chanConn) SetDeadline(time.Time) error      { return nil }
func (c *chanConn) SetReadDeadline(time.Time) error  { return nil }
func (c *chanConn) SetWriteDeadline(time.Time) error { return nil }

// ProbeSSH — снаружи по адресу отвечает SSH (баннер «SSH-2.0-»).
func ProbeSSH(ctx context.Context, host string, port int) error {
	c, err := Dial(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	b := make([]byte, 8)
	n, err := c.Read(b)
	if err != nil {
		return err
	}
	if string(b[:n]) != "SSH-2.0-"[:min(n, 8)] || n < 4 {
		return fmt.Errorf("вместо SSH ответило %q", b[:n])
	}
	return nil
}
