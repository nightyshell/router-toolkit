package appcat

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Управление установленным z2k (zapret2): службы, обновление geosite, веб-панель.
// Пути и команды сверены со скриптами z2k на роутере: веб-панель ставится отдельно (меню z2k → [P]),
// её файлы — /opt/zapret2/webpanel (port, bind), служба /opt/etc/init.d/S96z2k-webpanel, lighttpd из opkg.
// Пароля у панели нет: либо без входа (по умолчанию), либо логин/пароль веб-интерфейса роутера
// (Z2K_PANEL_AUTH=1 в /opt/zapret2/config) — хранить и показывать нечего.

const (
	z2kDir       = "opt/zapret2"
	z2kInitDir   = "opt/etc/init.d"
	z2kPanelInit = "S96z2k-webpanel"
	// Z2KPanelMinFree — сколько нужно свободного места в /opt под lighttpd + lighttpd-mod-cgi.
	Z2KPanelMinFree = 2 << 20
)

// Z2KSvc — служба z2k и признак, что её процесс работает.
type Z2KSvc struct {
	Name    string
	Running bool
}

// z2kProcs — что искать в командных строках процессов.
var z2kProcs = []struct{ name, match string }{
	{"nfqws2", "nfqws2"},
	{"z2k-scheduler", "z2k-scheduler.sh"},
	{"z2k-rt-proxy", "z2k-rt-proxy"},
	{"tg-tunnel", "tg-tunnel"},
}

// ProcCmdlines — командные строки всех процессов (подменяется в тестах).
var ProcCmdlines = func() []string {
	ents, _ := os.ReadDir("/proc")
	var out []string
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err == nil && len(b) > 0 {
			out = append(out, strings.ReplaceAll(string(b), "\x00", " "))
		}
	}
	return out
}

// Z2KServices — состояние служб z2k (только тех, чей init-скрипт есть).
func Z2KServices(root string) []Z2KSvc {
	cmd := ProcCmdlines()
	has := func(m string) bool {
		for _, c := range cmd {
			if strings.Contains(c, m) {
				return true
			}
		}
		return false
	}
	var out []Z2KSvc
	for _, p := range z2kProcs {
		out = append(out, Z2KSvc{p.name, has(p.match)})
	}
	return out
}

// Z2KPanel — состояние веб-панели z2k.
type Z2KPanel struct {
	Installed bool
	Running   bool
	Port      int
	Bind      string // адрес из настроек панели ("" — определяется установщиком)
	Auth      bool   // вход по логину/паролю веб-интерфейса роутера
}

func digits(s string, extra string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' || strings.ContainsRune(extra, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ReadZ2KPanel читает настройки веб-панели z2k (как lib/webpanel.sh: port/bind, Z2K_PANEL_AUTH).
func ReadZ2KPanel(root string) Z2KPanel {
	var p Z2KPanel
	dir := filepath.Join(root, z2kDir, "webpanel")
	st, err := os.Stat(filepath.Join(root, z2kInitDir, z2kPanelInit))
	if err == nil && st.Mode()&0o111 != 0 {
		if _, err := os.Stat(dir); err == nil {
			p.Installed = true
		}
	}
	p.Port = 8088
	if b, err := os.ReadFile(filepath.Join(dir, "port")); err == nil {
		if n, _ := strconv.Atoi(digits(string(b), "")); n > 0 && n < 65536 {
			p.Port = n
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "bind")); err == nil {
		p.Bind = digits(string(b), ".")
	}
	if b, err := os.ReadFile(filepath.Join(root, z2kDir, "config")); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Z2K_PANEL_AUTH="); ok {
				p.Auth = strings.Trim(v, `"' `) == "1"
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "var/run/z2k-webpanel.pid")); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 && pidAlive(pid) {
			p.Running = true
		}
	}
	return p
}

// pidAlive — жив ли процесс (подменяется в тестах).
var pidAlive = func(pid int) bool { return syscall.Kill(pid, 0) == nil }

// URL — адрес панели в домашней сети (lan — адрес роутера, если в настройках панели его нет).
func (p Z2KPanel) URL(lan string) string {
	ip := p.Bind
	if ip == "" || ip == "0.0.0.0" {
		ip = lan
	}
	if ip == "" {
		ip = "адрес-роутера"
	}
	return fmt.Sprintf("http://%s:%d/", ip, p.Port)
}

// Access — как входить в панель (без секретов).
func (p Z2KPanel) Access() string {
	if p.Auth {
		return "логин и пароль веб-интерфейса роутера"
	}
	return "без пароля — открыта всем в домашней сети"
}

func z2kInit(root, name string) string { return filepath.Join(root, z2kInitDir, name) }

// z2kWorkPanel — каталог, куда z2k кладёт файлы панели (подменяется в тестах).
var z2kWorkPanel = "/tmp/z2k/webpanel"

// z2kOrder — порядок запуска служб z2k (остановка — в обратном).
var z2kOrder = []string{"S51z2k-warp", "S96z2k-rt-proxy", "S97z2k-http-tunnel", "S98tg-tunnel", "S99zapret2", "S99z2k-scheduler"}

// Z2KRestart останавливает и запускает службы z2k (dropbear и rtk не трогает).
func Z2KRestart(ctx context.Context, root string, out io.Writer) error {
	var have []string
	for _, s := range z2kOrder {
		if st, err := os.Stat(z2kInit(root, s)); err == nil && st.Mode()&0o111 != 0 {
			have = append(have, s)
		}
	}
	if len(have) == 0 {
		return fmt.Errorf("службы z2k не найдены")
	}
	for i := len(have) - 1; i >= 0; i-- {
		step(ctx, out, "останавливаю %s", have[i])
		_ = RunOp(ctx, time.Minute, out, z2kInit(root, have[i]), "stop")
	}
	var failed []string
	for _, s := range have {
		step(ctx, out, "запускаю %s", s)
		if err := RunOp(ctx, 2*time.Minute, out, z2kInit(root, s), "start"); err != nil {
			failed = append(failed, s)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не запустились: %s", strings.Join(failed, ", "))
	}
	return nil
}

// Z2KGeosite обновляет списки geosite и перезапускает zapret2: nfqws2 перечитывает списки только при старте
// (так написано в z2k-geosite.sh, сам он службу не перезапускает).
func Z2KGeosite(ctx context.Context, root string, out io.Writer) error {
	script := filepath.Join(root, z2kDir, "z2k-geosite.sh")
	if err := z2kNeed(filepath.Join(root, z2kDir), "z2k-geosite.sh"); err != nil {
		return err
	}
	if err := z2kNeed(root, "opt/etc/init.d/S99zapret2"); err != nil {
		return err
	}
	step(ctx, out, "загрузка списков geosite")
	if err := RunOp(ctx, 10*time.Minute, out, z2kShell(root), script, "fetch"); err != nil {
		return fmt.Errorf("обновление geosite: %w", err)
	}
	step(ctx, out, "перезапуск zapret2 (nfqws2 перечитает списки)")
	if err := RunOp(ctx, 2*time.Minute, out, z2kInit(root, "S99zapret2"), "restart"); err != nil {
		return fmt.Errorf("перезапуск zapret2: %w", err)
	}
	return nil
}

// z2kPanelFetch — загрузка файлов панели для установленного выпуска z2k теми же функциями z2k
// (webpanel_refresh_source сверяет SHA256 по манифесту выпуска). Нужна, если /tmp/z2k очищен перезагрузкой.
func z2kPanelFetch(root string) []string {
	zd := filepath.Join(root, z2kDir)
	// Пути вшиты в сам скрипт: /bin/sh на Keenetic — обёртка над /opt/bin/sh, которая при «sh -c скрипт a b»
	// теряет позиционные аргументы ($1 пуст), из-за чего ZAPRET2_DIR становился пустым.
	q, w := shellQuote(zd), shellQuote(z2kWorkPanel)
	sh := `set -e; ZAPRET2_DIR=` + q + `; WORK_DIR=/tmp/z2k; Z2K_NONINTERACTIVE=1; export ZAPRET2_DIR WORK_DIR Z2K_NONINTERACTIVE
for m in utils auto_update webpanel; do . ` + q + `/lib/$m.sh; done
eval "$(sed -n '/^_z2k_manifest_sha()/,/^}/p' ` + q + `/z2k.sh)"
mkdir -p ` + w + `
webpanel_refresh_source ` + w
	return []string{z2kShell(root), "-c", sh}
}

// z2kShell — настоящий sh: /opt/bin/sh, если есть (обёртка /bin/sh Keenetic теряет аргументы после -c).
func z2kShell(root string) string {
	if fi, err := os.Stat(filepath.Join(root, "opt/bin/sh")); err == nil && !fi.IsDir() {
		return "/opt/bin/sh"
	}
	return "/bin/sh"
}

// z2kNeed проверяет, что нужные файлы z2k на месте, до запуска любых его скриптов.
func z2kNeed(base string, rels ...string) error {
	for _, r := range rels {
		if fi, err := os.Stat(filepath.Join(base, r)); err != nil || fi.IsDir() {
			return fmt.Errorf("нет файла z2k %s — z2k установлен не полностью", r)
		}
	}
	return nil
}

// Z2KFreeOpt — свободно в /opt (подменяется в тестах).
var Z2KFreeOpt = func(root string) uint64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Join(root, "opt"), &st); err != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize)
}

// Z2KPanelInstall ставит веб-панель z2k (как меню z2k → [P] → 1).
func Z2KPanelInstall(ctx context.Context, root string, out io.Writer) (err error) {
	z, _ := Find("z2k")
	before := takeSnap(root, z)
	defer func() {
		if err == nil {
			recordManifest(root, z, before, "", true)
		}
	}()
	if err := z2kNeed(filepath.Join(root, z2kDir), "lib/utils.sh", "lib/auto_update.sh", "lib/webpanel.sh", "z2k.sh", ".z2k-installed-tag"); err != nil {
		return err
	}
	if f := Z2KFreeOpt(root); f < Z2KPanelMinFree {
		return fmt.Errorf("мало места во встроенной памяти /opt: свободно %.1f МиБ, нужно ≥ %d МиБ под lighttpd", float64(f)/(1<<20), Z2KPanelMinFree>>20)
	}
	step(ctx, out, "загрузка файлов веб-панели для установленного выпуска z2k")
	a := z2kPanelFetch(root)
	if err := RunOp(ctx, 5*time.Minute, out, a[0], a[1:]...); err != nil {
		return fmt.Errorf("файлы веб-панели не загрузились: %w", err)
	}
	if err := z2kNeed(z2kWorkPanel, "install.sh"); err != nil {
		return fmt.Errorf("файлы веб-панели загружены не полностью: %w", err)
	}
	step(ctx, out, "установка веб-панели (lighttpd + lighttpd-mod-cgi)")
	if err := RunOp(ctx, 10*time.Minute, out, z2kShell(root), z2kWorkPanel+"/install.sh"); err != nil {
		return fmt.Errorf("установщик веб-панели: %w", err)
	}
	if !ReadZ2KPanel(root).Installed {
		return fmt.Errorf("установщик завершился, но службы %s нет", z2kPanelInit)
	}
	return nil
}

// Z2KPanelRestart перезапускает веб-панель.
func Z2KPanelRestart(ctx context.Context, root string, out io.Writer) error {
	if !ReadZ2KPanel(root).Installed {
		return fmt.Errorf("веб-панель не установлена")
	}
	step(ctx, out, "перезапуск %s", z2kPanelInit)
	return RunOp(ctx, time.Minute, out, z2kInit(root, z2kPanelInit), "restart")
}

// Z2KPanelRemove удаляет веб-панель её собственным uninstall.sh; файлы скачиваются заново, если их нет.
func Z2KPanelRemove(ctx context.Context, root string, out io.Writer) (err error) {
	defer func() {
		if err == nil && !ReadZ2KPanel(root).Installed {
			forgetPanel(root)
		}
	}()
	un := z2kWorkPanel + "/uninstall.sh"
	if _, err := os.Stat(un); err != nil {
		step(ctx, out, "загрузка файлов веб-панели")
		if z2kNeed(filepath.Join(root, z2kDir), "lib/utils.sh", "lib/auto_update.sh", "lib/webpanel.sh", "z2k.sh") == nil {
			a := z2kPanelFetch(root)
			_ = RunOp(ctx, 5*time.Minute, out, a[0], a[1:]...)
		}
	}
	if _, err := os.Stat(un); err == nil {
		step(ctx, out, "удаление веб-панели")
		return RunOp(ctx, 5*time.Minute, out, z2kShell(root), un)
	}
	// как в меню z2k без исходников: остановить службу и убрать файлы панели
	step(ctx, out, "остановка и удаление файлов панели")
	_ = RunOp(ctx, time.Minute, out, z2kInit(root, z2kPanelInit), "stop")
	os.Remove(z2kInit(root, z2kPanelInit))
	return os.RemoveAll(filepath.Join(root, z2kDir, "webpanel"))
}
