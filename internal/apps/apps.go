// Package apps: каталог известных веб-приложений Entware/Keenetic и
// определение, какие из них реально слушают порт (через /proc/net/tcp{,6}).
// Порты по умолчанию взяты из документации проектов (см. docs/SOURCES.md);
// многие утилиты переходят на другой порт, если умолчание занято, поэтому
// дополнительно читаем их конфиги, где формат известен.
package apps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type App struct {
	ID      string
	Name    string
	Port    int
	Proto   string // http | tcp (ssh)
	Note    string
	portCfg func() int // чтение фактического порта из конфига, если известно
}

var Catalog = []App{
	{ID: "keenetic", Name: "Веб-интерфейс роутера (NDMS)", Port: 80, Proto: "http"},
	{ID: "ssh", Name: "SSH Entware (dropbear)", Port: 222, Proto: "tcp", Note: "22, если в прошивке нет компонента SSH", portCfg: dropbearPort},
	{ID: "awg-manager", Name: "AWG Manager", Port: 2222, Proto: "http", portCfg: awgPort},
	{ID: "magitrickle", Name: "MagiTrickle", Port: 8080, Proto: "http"},
	{ID: "firc", Name: "firc", Port: 666, Proto: "http", Note: "запасные порты 999,1666,2666,9999"},
	{ID: "z2k", Name: "z2k web-панель", Port: 8088, Proto: "http", Note: "по умолчанию без пароля!"},
	{ID: "nfqws-web", Name: "nfqws-keenetic-web", Port: 90, Proto: "http"},
	{ID: "nfqws2-ui", Name: "nfqws2-ui", Port: 8090, Proto: "http"},
	{ID: "mihomo-ui", Name: "Mihomo/sing-box Clash API UI", Port: 9090, Proto: "http"},
}

func Get(id string) (App, bool) {
	for _, a := range Catalog {
		if a.ID == id {
			return a, true
		}
	}
	return App{}, false
}

// ActualPort возвращает порт из конфига приложения или порт по умолчанию.
func (a App) ActualPort() int {
	if a.portCfg != nil {
		if p := a.portCfg(); p > 0 {
			return p
		}
	}
	return a.Port
}

func awgPort() int {
	b, err := os.ReadFile("/opt/etc/awg-manager/settings.json")
	if err != nil {
		return 0
	}
	var s struct {
		Port int `json:"port"`
	}
	json.Unmarshal(b, &s)
	return s.Port
}

func dropbearPort() int {
	b, err := os.ReadFile("/opt/etc/config/dropbear.conf")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "PORT="); ok {
			p, _ := strconv.Atoi(v)
			return p
		}
	}
	return 0
}

// ListeningPorts — множество TCP-портов в состоянии LISTEN.
func ListeningPorts() map[int]bool {
	out := map[int]bool{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan()
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 4 || fs[3] != "0A" {
				continue
			}
			if i := strings.LastIndexByte(fs[1], ':'); i > 0 {
				if p, err := strconv.ParseInt(fs[1][i+1:], 16, 32); err == nil {
					out[int(p)] = true
				}
			}
		}
		fh.Close()
	}
	return out
}

func (a App) String() string {
	return fmt.Sprintf("%-12s :%-5d %s %s", a.ID, a.ActualPort(), a.Name, a.Note)
}
