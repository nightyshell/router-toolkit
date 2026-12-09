//go:build !no_remote

package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/ipcheck"
)

// «Прямой» доступ по белому IP: тот же прокси с ключом слушает порт на всех интерфейсах, и ссылка вида
// http://<внешний IP>:<порт>/?k=… работает без зарубежных туннелей. Если роутер стоит за вышестоящим
// роутером (WAN — частный адрес, снаружи — белый), на вышестоящем нужен проброс этого порта.
// Включается только настройкой remote.direct = true. Межсетевой экран Keenetic через RCI не трогаем.

type directInfo struct {
	Port     int
	External string // внешний адрес (белый IP)
	WAN      string // адрес WAN этого роутера
	Behind   bool   // WAN частный, а снаружи белый — роутер за другим роутером
	Err      string
	stop     func()
}

func directEnabled(env *core.Env) bool {
	return env != nil && env.Cfg != nil && env.Cfg.Bool("remote.direct", false)
}

func directPort(env *core.Env) int {
	n, err := strconv.Atoi(env.Cfg.Str("remote.direct_port", "18443"))
	if err != nil || n < 1024 || n > 65535 {
		return 18443
	}
	return n
}

// startDirect открывает публичный слушатель прокси, если режим включён.
func (a *access) startDirect() {
	if !directEnabled(a.env) || a.Proxy == nil {
		return
	}
	d := &directInfo{Port: directPort(a.env)}
	stop, err := a.Proxy.ListenPublic(d.Port)
	if err != nil {
		d.Err = err.Error()
		log.Printf("прямой доступ: порт %d не открыт: %v", d.Port, err)
	} else {
		d.stop = stop
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		r, cerr := ipcheck.Check(ctx, ipAddrFromCfg(ctx, a.env), a.env.Cfg.List("ip.services", ipcheck.DefaultServices))
		cancel()
		if cerr != nil {
			d.Err = "внешний адрес не определён: " + cerr.Error()
		}
		if h := a.env.Cfg.Str("remote.direct_host", ""); h != "" {
			d.External = h
		} else if r.External.IsValid() {
			d.External = r.External.String()
		}
		if r.WAN.IsValid() {
			d.WAN = r.WAN.String()
			d.Behind = !ipcheck.IsPublic(r.WAN) && ipcheck.IsPublic(r.External)
		}
		log.Printf("прямой доступ: прокси с ключом слушает порт %d", d.Port)
	}
	tunMu.Lock()
	a.direct = d
	tunMu.Unlock()
}

func (a *access) stopDirect() {
	if a.direct != nil && a.direct.stop != nil {
		a.direct.stop()
		a.direct.stop = nil
	}
}

// directText — блок про прямой доступ в сообщении бота (вызывать под tunMu).
func (a *access) directText() string {
	d := a.direct
	if d == nil {
		return ""
	}
	if d.stop == nil {
		return "\n❌ Прямой доступ по белому IP не открыт: " + d.Err + "\n"
	}
	host := d.External
	if host == "" {
		host = "<внешний IP>"
	}
	url := a.Proxy.AccessURL(fmt.Sprintf("http://%s:%d", host, d.Port))
	s := "\n🌐 Прямой доступ по белому IP (без туннелей):\n" + url + "\n"
	if d.Behind {
		wan := d.WAN
		s += fmt.Sprintf("Роутер стоит за вышестоящим роутером (его WAN %s). На вышестоящем роутере (обычно 192.168.1.1) нужен проброс порта: "+
			"TCP %d → %s:%d. Если у провайдера/вышестоящего роутера включён свой межсетевой экран для входящих — разрешите этот порт и там.\n", wan, d.Port, wan, d.Port)
	}
	s += "Трафик по этой ссылке идёт без TLS (http) — не пользуйтесь ей в чужих сетях.\n"
	return s
}
