package debugssh

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestSSHOverWebSocket(t *testing.T) {
	s, keys, _ := startTest(t)
	signer, line := newClientKey(t)
	AddKey(keys, line)
	tok := NewToken()
	port, stop, err := ServeHTTP(WSHandler(s, tok))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	// чужие пути — 404, секретный GET — маркер
	for _, p := range []string{"/", "/ws/", "/ws/" + tok + "x", "/ws/wrong"} {
		r, err := http.Get(base + p)
		if err != nil || r.StatusCode != 404 {
			t.Fatalf("%s: %v %v", p, r.StatusCode, err)
		}
	}
	if err := ProbeHTTPS(context.Background(), http.DefaultClient, base+"/ws/"+tok); err != nil {
		t.Fatal(err)
	}
	if err := ProbeWS(context.Background(), base+"/ws/"+tok); err != nil {
		t.Fatalf("ProbeWS: %v", err)
	}
	if err := ProbeWS(context.Background(), base+"/ws/wrong"); err == nil {
		t.Fatal("ProbeWS прошёл по неверному токену")
	}
	if _, err := DialWS(context.Background(), base+"/ws/wrong"); err == nil {
		t.Fatal("WebSocket по неверному токену")
	}
	run := func(t *testing.T) {
		wc, err := DialWS(context.Background(), base+"/ws/"+tok)
		if err != nil {
			t.Fatal(err)
		}
		cc, chans, reqs, err := ssh.NewClientConn(wc, "rtk", &ssh.ClientConfig{User: "root",
			Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(s.HostKey.PublicKey()), Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		c := ssh.NewClient(cc, chans, reqs)
		defer c.Close()
		ss, _ := c.NewSession()
		big := strings.Repeat("0123456789abcdef", 20000) // 320 КБ: несколько кадров
		ss.Stdin = strings.NewReader(big)
		out, err := ss.Output("wc -c")
		if err != nil || strings.TrimSpace(string(out)) != strconv.Itoa(len(big)) {
			t.Fatalf("wc: %q %v", out, err)
		}
	}
	t.Run("direct", run)
	// через HTTP-прокси CONNECT
	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer pl.Close()
	connects := 0
	go func() {
		for {
			c, err := pl.Accept()
			if err != nil {
				return
			}
			go func() {
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != "CONNECT" {
					c.Close()
					return
				}
				connects++
				u, err := net.Dial("tcp", req.Host)
				if err != nil {
					c.Close()
					return
				}
				io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				go io.Copy(u, br)
				io.Copy(c, u)
				c.Close()
			}()
		}
	}()
	t.Setenv("HTTP_PROXY", "http://"+pl.Addr().String())
	t.Setenv("NO_PROXY", "")
	t.Run("proxy", run)
	if connects == 0 {
		t.Fatal("прокси не использован")
	}
}
