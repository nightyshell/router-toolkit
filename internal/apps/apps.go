// Package apps: каталог известных веб-приложений Entware/Keenetic и
// определение, какие из них реально установлены или слушают порт (через /proc/net/tcp{,6}).
package apps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type App struct {
	ID       string
	Name     string
	Port     int
	Proto    string // http | tcp (ssh)
	Note     string
	Always   bool     // встроенное в прошивку (например, веб-интерфейс Keenetic)
	Paths    []string // бинарники, init-скрипты или каталоги конфигов (относительно root)
	OpkgPkgs []string // имена пакетов в /opt/lib/opkg/status
	portCfg  func() int
	bindCfg  func() string
}

var Catalog = []App{
	{ID: "keenetic", Name: "Веб-интерфейс роутера (NDMS)", Port: 80, Proto: "http", Always: true},
	{ID: "ssh", Name: "SSH Entware (dropbear)", Port: 222, Proto: "tcp", Note: "22, если в прошивке нет компонента SSH",
		Paths: []string{"opt/sbin/dropbear", "opt/etc/init.d/S51dropbear"}, OpkgPkgs: []string{"dropbear"}, portCfg: dropbearPort},
	{ID: "awg-manager", Name: "AWG Manager", Port: 2222, Proto: "http",
		Paths: []string{"opt/etc/awg-manager", "opt/bin/awg-manager", "opt/etc/init.d/S99awg-manager"}, OpkgPkgs: []string{"awg-manager"}, portCfg: awgPort},
	{ID: "magitrickle", Name: "MagiTrickle", Port: 8080, Proto: "http",
		Paths: []string{"opt/bin/magitrickle", "opt/etc/magitrickle", "opt/etc/init.d/S99magitrickle"}, OpkgPkgs: []string{"magitrickle"}},
	{ID: "firc", Name: "firc", Port: 666, Proto: "http", Note: "запасные порты 999,1666,2666,9999",
		Paths: []string{"opt/bin/firc", "opt/etc/firc", "opt/etc/init.d/S99firc"}, OpkgPkgs: []string{"firc"}},
	// Веб-панель z2k ставится отдельно от z2k (меню z2k → [P]); признак — её служба, порт — из её настроек.
	{ID: "z2k", Name: "Веб-панель z2k", Port: 8088, Proto: "http", Note: "по умолчанию без пароля!",
		Paths: []string{"opt/etc/init.d/S96z2k-webpanel"}, portCfg: z2kPanelPort, bindCfg: z2kPanelBind},
	{ID: "nfqws-web", Name: "nfqws-keenetic-web", Port: 90, Proto: "http",
		Paths: []string{"opt/share/www/nfqws", "opt/etc/nfqws"}, OpkgPkgs: []string{"nfqws-keenetic-web"}},
	{ID: "nfqws2-ui", Name: "nfqws2-ui", Port: 8090, Proto: "http",
		Paths: []string{"opt/etc/nfqws2", "opt/bin/nfqws2-ui"}, OpkgPkgs: []string{"nfqws2-ui", "nfqws2-keenetic-web"}},
	{ID: "mihomo-ui", Name: "Mihomo/sing-box Clash API UI", Port: 9090, Proto: "http",
		Paths: []string{"opt/bin/mihomo", "opt/bin/sing-box", "opt/etc/sing-box", "opt/etc/mihomo"}, OpkgPkgs: []string{"mihomo", "sing-box", "sing-box-go"}},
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

// IsInstalled проверяет, установлено ли приложение (встроенное, пакет opkg, бинарник/конфиг или слушает порт).
func (a App) IsInstalled(root string, lp map[int]bool, installedPkgs map[string]bool) bool {
	if a.Always {
		return true
	}
	if lp != nil && lp[a.ActualPort()] {
		return true
	}
	for _, pkg := range a.OpkgPkgs {
		if installedPkgs[pkg] {
			return true
		}
	}
	for _, rel := range a.Paths {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			return true
		}
	}
	return false
}

// InstalledCatalog возвращает только реально присутствующие на роутере приложения из Catalog.
func InstalledCatalog(root string, lp map[int]bool) []App {
	pkgs := readOpkgInstalled(filepath.Join(root, "opt/lib/opkg/status"))
	var out []App
	for _, a := range Catalog {
		if a.IsInstalled(root, lp, pkgs) {
			out = append(out, a)
		}
	}
	return out
}

func readOpkgInstalled(statusPath string) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(statusPath)
	if err != nil {
		return out
	}
	defer f.Close()
	var pkg string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		ln := sc.Text()
		if v, ok := strings.CutPrefix(ln, "Package:"); ok {
			pkg = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(ln, "Status:"); ok {
			if pkg != "" && strings.Contains(v, "installed") {
				out[pkg] = true
			}
		} else if strings.TrimSpace(ln) == "" {
			pkg = ""
		}
	}
	return out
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

// BindHost — адрес, к которому привязан веб-сервер приложения ("" — неизвестно).
func (a App) BindHost() string {
	if a.bindCfg == nil {
		return ""
	}
	return a.bindCfg()
}

// z2kPanelBind читает bind веб-панели z2k (файл рядом с port).
func z2kPanelBind() string {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(z2kPanelFile), "bind"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// z2kPanelFile — файл порта веб-панели z2k (подменяется в тестах).
var z2kPanelFile = "/opt/zapret2/webpanel/port"

func z2kPanelPort() int {
	b, err := os.ReadFile(z2kPanelFile)
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return p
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
