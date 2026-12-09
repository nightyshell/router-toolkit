package webproxy

import (
	"fmt"
	"net"
	"net/http"
	"time"
)

// ListenPublic открывает тот же прокси с тем же ключом на 0.0.0.0:port — для «прямого» доступа по белому IP
// (проброс порта на вышестоящем роутере). Без ключа не открываем: порт был бы доступен всем.
// Возвращает функцию остановки.
func (p *Proxy) ListenPublic(port int) (func(), error) {
	if p == nil {
		return nil, fmt.Errorf("прокси не запущен")
	}
	if p.Key == "" {
		return nil, fmt.Errorf("прямой доступ требует ключ (remote.gate = true)")
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:           p.handler(),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go srv.Serve(ln)
	return func() { srv.Close() }, nil
}
