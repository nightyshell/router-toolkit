//go:build !no_tgbot

package main

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
)

// Строка «белый/серый IP» для раздела «🌍 Доменное имя и доступ»: результат кешируется (ipStatusTTL), проверка
// идёт с коротким тайм-аутом и в фоне — раздел открывается сразу; без связи — последний известный результат
// или честное «не удалось проверить».

var (
	ipStatusTTL     = 5 * time.Minute
	ipStatusTimeout = 8 * time.Second
	ipStatusCheck   = func(ctx context.Context, env *core.Env) (ipcheck.Result, error) {
		var wan netip.Addr
		if a, _ := detectWANAddr(ctx, env); a != "" {
			wan, _ = netip.ParseAddr(a)
		}
		return ipcheck.Check(ctx, wan, env.Cfg.List("ip.services", ipcheck.DefaultServices))
	}

	ipStMu               sync.Mutex
	ipStLine             string
	ipStKnown, ipStWhite bool // результат последней удачной проверки
	ipStAt               time.Time
	ipStBusy             chan struct{} // идёт проверка: ждущие получают её результат
)

// ipStatusLine — короткая строка статуса IP (с кешем).
func ipStatusLine(ctx context.Context, env *core.Env) string {
	ipStMu.Lock()
	if ipStLine != "" && time.Since(ipStAt) < ipStatusTTL {
		l := ipStLine
		ipStMu.Unlock()
		return l
	}
	busy := ipStBusy
	if busy == nil {
		busy = make(chan struct{})
		ipStBusy = busy
		go ipStatusRefresh(env, busy)
	}
	ipStMu.Unlock()
	select {
	case <-busy:
	case <-ctx.Done():
	}
	ipStMu.Lock()
	defer ipStMu.Unlock()
	return ipStLine
}

func ipStatusRefresh(env *core.Env, done chan struct{}) {
	defer func() {
		_ = recover()
		ipStMu.Lock()
		ipStBusy = nil
		ipStMu.Unlock()
		close(done)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), ipStatusTimeout)
	defer cancel()
	r, err := ipStatusCheck(ctx, env)
	ipStMu.Lock()
	defer ipStMu.Unlock()
	if err != nil {
		if ipStLine == "" || !ipStAt.IsZero() && time.Since(ipStAt) > 24*time.Hour {
			ipStLine = "❔ Тип IP: не удалось проверить (нет ответа сервисов) — попробуйте позже"
		}
		return
	}
	ipStLine, ipStAt = renderIPStatus(r), time.Now()
	ipStKnown, ipStWhite = true, r.White
}

// renderIPStatus — «🟢 IP: белый · WAN … · снаружи …».
func renderIPStatus(r ipcheck.Result) string {
	s := "🟠 IP: серый (CGNAT / за NAT) — снаружи только через туннель"
	if r.White {
		s = "🟢 IP: белый (публичный) — можно открыть порт на WAN"
	}
	if r.WAN.IsValid() {
		s += "\nWAN " + r.WAN.String()
	}
	if r.External.IsValid() {
		s += " · снаружи " + r.External.String()
	} else {
		s += " · внешний IP не получен"
	}
	return s
}

// ipWhiteKnown — белый ли IP по последней удачной проверке (known=false — ещё не проверяли или не удалось).
func ipWhiteKnown() (white, known bool) {
	ipStMu.Lock()
	defer ipStMu.Unlock()
	return ipStWhite, ipStKnown
}
