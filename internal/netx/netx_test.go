package netx

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestHTTPConnectDialerSilentProxy(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			if _, err := ln.Accept(); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := HTTPConnectDialer(ln.Addr().String())(ctx, "tcp", "api.telegram.org:443")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ожидалась ошибка")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP CONNECT завис на молчащем прокси")
	}
}
