package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// fakeBore — минимальный сервер протокола bore: управляющее соединение + публичный порт.
func fakeBore(t *testing.T) (ctlPort int, closeFn func()) {
	ctl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pubPort := pub.Addr().(*net.TCPAddr).Port
	pending := make(chan net.Conn, 4)
	ids := make(chan string, 4)
	go func() { // публичные посетители
		for {
			c, err := pub.Accept()
			if err != nil {
				return
			}
			pending <- c
			ids <- fmt.Sprintf("00000000-0000-0000-0000-%012d", len(ids))
		}
	}()
	waiting := map[string]net.Conn{}
	go func() {
		for {
			c, err := ctl.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				br := bufio.NewReader(c)
				m, err := br.ReadString(0)
				if err != nil {
					c.Close()
					return
				}
				switch {
				case m == `{"Hello":0}`+"\x00":
					fmt.Fprintf(c, `{"Hello":%d}`+"\x00", pubPort)
					for {
						select {
						case v := <-pending:
							id := <-ids
							waiting[id] = v
							fmt.Fprintf(c, `{"Connection":%q}`+"\x00", id)
						case <-time.After(100 * time.Millisecond):
							if _, err := c.Write([]byte(`"Heartbeat"` + "\x00")); err != nil {
								return
							}
						}
					}
				default: // Accept
					var id string
					fmt.Sscanf(m, `{"Accept":%q}`, &id)
					v := waiting[id]
					if v == nil {
						c.Close()
						return
					}
					go io.Copy(v, br)
					io.Copy(c, v)
					c.Close()
					v.Close()
				}
			}(c)
		}
	}()
	return ctl.Addr().(*net.TCPAddr).Port, func() { ctl.Close(); pub.Close() }
}

func TestBoreClient(t *testing.T) {
	cp, stop := fakeBore(t)
	defer stop()
	oh, op := boreHost, borePort
	boreHost, borePort = "127.0.0.1", cp
	defer func() { boreHost, borePort = oh, op }()

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "привет из локального")
	}))
	defer local.Close()
	lu, _ := url.Parse(local.URL)
	lp, _ := strconv.Atoi(lu.Port())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := startBore(ctx, lp)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	resp, err := http.Get(c.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "привет из локального" {
		t.Fatalf("ответ: %q", b)
	}
	c.Stop()
	select {
	case <-c.Done:
	case <-time.After(2 * time.Second):
		t.Fatal("Done не закрыт после Stop")
	}
}
