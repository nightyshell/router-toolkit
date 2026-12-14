package tunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"net"
	"strings"
	"sync"
	"time"
)

var (
	boreHost = "bore.pub"
	borePort = 7835
)

// startBore — клиент протокола bore (ekzhang/bore): JSON-сообщения через нулевой байт.
// Клиент: {"Hello":0} → сервер {"Hello":<порт>}; затем {"Connection":"<uuid>"} на каждое входящее соединение,
// клиент открывает новое соединение к серверу, шлёт {"Accept":"<uuid>"} и дальше гонит сырые байты.
// {"Challenge":…} — сервер с секретом (у bore.pub его нет). Сервер шлёт "Heartbeat" каждые ~500 мс.
func startBore(ctx context.Context, port int) (*NativeConn, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ctl, err := dialHost(cctx, boreHost, borePort)
	if err != nil {
		return nil, fmt.Errorf("bore.pub не отвечает: %w", err)
	}
	br := bufio.NewReader(ctl)
	if _, err := ctl.Write([]byte(`{"Hello":0}` + "\x00")); err != nil {
		ctl.Close()
		return nil, err
	}
	ctl.SetReadDeadline(time.Now().Add(10 * time.Second))
	msg, err := readNul(br)
	if err != nil {
		ctl.Close()
		return nil, fmt.Errorf("bore.pub: нет ответа: %w", err)
	}
	var hello struct {
		Hello     *int    `json:"Hello"`
		Error     *string `json:"Error"`
		Challenge *string `json:"Challenge"`
	}
	if err := json.Unmarshal([]byte(msg), &hello); err != nil || hello.Hello == nil {
		ctl.Close()
		switch {
		case hello.Error != nil:
			return nil, fmt.Errorf("bore.pub: %s", *hello.Error)
		case hello.Challenge != nil:
			return nil, fmt.Errorf("bore.pub требует секрет")
		}
		return nil, fmt.Errorf("bore.pub: непонятный ответ %q", msg[:min(len(msg), 80)])
	}
	rport := *hello.Hello
	done := make(chan struct{})
	wctx, wcancel := context.WithCancel(ctx)
	var once sync.Once
	stop := func() { once.Do(func() { wcancel(); ctl.Close(); close(done) }) }
	go func() { defer safe.Recover("tunnel/bore"); <-wctx.Done(); stop() }()
	go func() {
		defer safe.Recover("tunnel/bore")
		defer stop()
		for {
			ctl.SetReadDeadline(time.Now().Add(10 * time.Second)) // сервер шлёт heartbeat каждые 500 мс
			m, err := readNul(br)
			if err != nil {
				return
			}
			var c struct {
				Connection string `json:"Connection"`
			}
			if strings.HasPrefix(m, "{") && json.Unmarshal([]byte(m), &c) == nil && c.Connection != "" {
				safe.Go("bore", func() { boreAccept(wctx, c.Connection, port) })
			}
		}
	}()
	return &NativeConn{URL: fmt.Sprintf("http://%s:%d", boreHost, rport), Done: done, Stop: stop}, nil
}

func boreAccept(ctx context.Context, id string, lport int) {
	sc, err := dialHost(ctx, boreHost, borePort)
	if err != nil {
		return
	}
	go func() { defer safe.Recover("tunnel/bore"); <-ctx.Done(); sc.Close() }()
	if _, err := sc.Write([]byte(fmt.Sprintf(`{"Accept":%q}`, id) + "\x00")); err != nil {
		sc.Close()
		return
	}
	lc, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", lport), 5*time.Second)
	if err != nil {
		sc.Close()
		return
	}
	pipe(sc, lc)
}

func readNul(br *bufio.Reader) (string, error) {
	s, err := br.ReadString(0)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(s, "\x00"), nil
}
