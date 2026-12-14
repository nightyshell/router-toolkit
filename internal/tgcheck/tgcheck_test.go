package tgcheck

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/netx"
)

// Регрессия «бот молчал двое суток после перезагрузки»: HTTP-прокси принимает TCP и ничего не отвечает.
// Раньше проба висела вечно (у HTTP CONNECT не было срока), и цикл выбора маршрута не возвращался.
func silentProxy(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c // принимаем и молчим
		}
	}()
	return ln.Addr().String()
}

func TestProbeSilentHTTPProxyTimesOut(t *testing.T) {
	old := ProbeMax
	ProbeMax = 800 * time.Millisecond
	defer func() { ProbeMax = old }()
	p := ProbeRoute(context.Background(), netx.Route("http://"+silentProxy(t)))
	if p.OK || p.Err == "" {
		t.Fatalf("проба через молчащий прокси: %+v", p)
	}
}

func TestProbeSilentSocksProxyTimesOut(t *testing.T) {
	old := ProbeMax
	ProbeMax = 800 * time.Millisecond
	defer func() { ProbeMax = old }()
	done := make(chan Probe, 1)
	go func() { done <- ProbeRoute(context.Background(), netx.Route("socks5://"+silentProxy(t))) }()
	select {
	case p := <-done:
		if p.OK {
			t.Fatal("ok")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("проба зависла")
	}
}

func TestSelectNeverBlocksForever(t *testing.T) {
	old := ProbeMax
	ProbeMax = 500 * time.Millisecond
	defer func() { ProbeMax = old }()
	a, b := silentProxy(t), silentProxy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	r, probes := Select(ctx, []netx.Route{netx.Route("http://" + a), netx.Route("socks5://" + b)})
	if r != "" || len(probes) != 2 || time.Since(start) > 4*time.Second {
		t.Fatalf("r=%q probes=%v за %v", r, probes, time.Since(start))
	}
}
