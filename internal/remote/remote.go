// Package remote: включение удалённого доступа к веб-интерфейсам и SSH.
//
// Белый IP: временно открываем порт сервиса на WAN правилом iptables
// (цепочка RTK_IN), с ограничением по времени (TTL) и, по желанию, по IP источника.
// NDMS перезаписывает таблицы netfilter, поэтому правила восстанавливает
// хук /opt/etc/ndm/netfilter.d/50-rtk.sh, вызывающий `rtk remote fw-apply`.
// Для имени используется DDNS (DuckDNS — бесплатно, HTTP API).
//
// Серый IP: открыть порт нельзя, используется модуль tunnel (обратный туннель).
package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const StateFile = "/opt/etc/rtk/remote.json"

type Rule struct {
	App     string    `json:"app"`
	Port    int       `json:"port"`
	Source  string    `json:"source,omitempty"` // CIDR или пусто = любой
	Expires time.Time `json:"expires"`
}

type State struct {
	Rules []Rule `json:"rules"`
}

func Load() State {
	var s State
	b, err := os.ReadFile(StateFile)
	if err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func (s State) Save() error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(StateFile, b, 0600)
}

// Prune убирает истёкшие правила.
func (s *State) Prune(now time.Time) {
	k := s.Rules[:0]
	for _, r := range s.Rules {
		if r.Expires.After(now) {
			k = append(k, r)
		}
	}
	s.Rules = k
}

// FWApply пересоздаёт цепочку RTK_IN по состоянию. Идемпотентно.
// wanIf — Linux-имя текущего WAN (DetectWAN: WifiStation, Ethernet, PPPoE…).
func FWApply(s State, wanIf string, out io.Writer) error {
	if wanIf == "" {
		return fmt.Errorf("неизвестно Linux-имя WAN: rtk router wan, либо задайте remote.wan_iface")
	}
	ipt := func(args ...string) error {
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "iptables", append([]string{"-w"}, args...)...)
		cmd.Stdout, cmd.Stderr = out, out
		return cmd.Run()
	}
	if ipt("-N", "RTK_IN") != nil {
		ipt("-F", "RTK_IN")
	}
	if ipt("-C", "INPUT", "-i", wanIf, "-j", "RTK_IN") != nil {
		if err := ipt("-I", "INPUT", "1", "-i", wanIf, "-j", "RTK_IN"); err != nil {
			return err
		}
	}
	for _, r := range s.Rules {
		args := []string{"-A", "RTK_IN", "-p", "tcp", "--dport", strconv.Itoa(r.Port)}
		if r.Source != "" {
			args = append(args, "-s", r.Source)
		}
		args = append(args, "-m", "comment", "--comment", "rtk:"+r.App, "-j", "ACCEPT")
		if err := ipt(args...); err != nil {
			return err
		}
	}
	return nil
}

// DuckDNSUpdate: https://www.duckdns.org/update?domains=..&token=..[&ip=..]
func DuckDNSUpdate(ctx context.Context, hc *http.Client, domain, token, ip string) error {
	q := url.Values{"domains": {domain}, "token": {token}}
	if ip != "" {
		q.Set("ip", ip)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://www.duckdns.org/update?"+q.Encode(), nil)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if strings.TrimSpace(string(b)) != "OK" {
		return fmt.Errorf("duckdns: %q", b)
	}
	return nil
}
