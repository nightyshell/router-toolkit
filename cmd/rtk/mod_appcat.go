//go:build !no_pkg

package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/appcat"
	"github.com/nightyshell/router-toolkit/internal/backup"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/memlimit"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

type appcatMod struct{}

func init() { core.Register(appcatMod{}) }

func (appcatMod) Name() string { return "apps" }
func (appcatMod) Start(ctx context.Context, _ *core.Env) error {
	// слежение за пакетами, которые приложения каталога доустанавливают сами (перенос на USB)
	safe.Go("apps: слежение за opkg", func() { appcat.WatchOpkg(ctx, appRoot, log.Writer()) })
	safe.Go("apps: слежение за файлами приложений", func() { appcat.WatchLooseFiles(ctx, appRoot, log.Writer()) })
	return nil
}

func (appcatMod) Commands() []core.Command {
	return []core.Command{
		{Name: "catalog", Label: "Каталог утилит (1 клик)", Help: "z2k, nfqws2, awg-manager, firc, magitrickle, sing-box — установка/обновление/удаление", TG: true, Menu: menu.Apps, Run: cmdAppCatalog},
	}
}

func cmdAppCatalog(ctx context.Context, env *core.Env, a []string) error {
	var pkgs []storage.OpkgPkg
	if b, err := os.ReadFile("/opt/lib/opkg/status"); err == nil {
		pkgs = storage.ParseStatus(b)
	}
	sizes := map[string]storage.AppSize{}
	for _, s := range storage.AppSizes("/", pkgs) {
		sizes[s.Spec.ID] = s
	}
	// файлы были на USB, а его отформатировали/вынули: от приложения остались только ссылки
	broken := map[string]bool{}
	for _, app := range appcat.Catalog {
		if appcat.HasLeftovers(appRoot, app) {
			broken[app.ID] = true
			s := sizes[app.ID]
			s.Installed = false
			sizes[app.ID] = s
		}
	}

	appID := ""
	if len(a) > 0 {
		appID = a[0]
	} else {
		var ch []core.Choice
		for _, app := range appcat.Catalog {
			st := "не установлено"
			if broken[app.ID] {
				st = "⚠️ нет файлов на USB"
				if !appcat.BrokenUSB(appRoot, app) {
					st = "⚠️ остались хвосты"
				}
			} else if s, ok := sizes[app.ID]; ok && s.Installed {
				st = "установлено · " + storage.Human(s.Size)
				if s.OnUSB {
					st += " (USB)"
				}
			}
			ch = append(ch, core.Choice{ID: app.ID, Label: app.Name + " · " + st, Detail: app.Desc})
		}
		var err error
		appID, err = env.UI.Choose(ctx, "🧩 Каталог утилит Entware (в один клик):\nВыберите приложение:", ch)
		if err != nil {
			return err
		}
	}

	app, ok := appcat.Find(appID)
	if !ok {
		return fmt.Errorf("неизвестное приложение %q", appID)
	}
	ms, _ := storage.Mounts()
	opt, _ := storage.OptUsage(ms)
	usbMount := findUSBDir("APPS", "RTK", "RTKUTIL", "DATA")
	var usbAvail uint64
	if usbMount != "" {
		usbAvail = backup.FreeBytes(usbMount)
	}
	ramMB := memlimit.TotalRAMMiB("/proc/meminfo")
	chk := appcat.Check(app, opt.Avail, usbAvail, ramMB)
	cur := sizes[app.ID]

	var info strings.Builder
	fmt.Fprintf(&info, "📦 %s\n%s\n\nПримерный размер: ~%d МиБ · Мин. RAM: %d МБ (рек. %d МБ)\n",
		app.Name, app.Desc, app.EstDiskMB, app.MinRAMMB, app.RecRAMMB)
	if cur.Installed {
		fmt.Fprintf(&info, "Статус: установлено (%s)\n", storage.Human(cur.Size))
	} else if broken[app.ID] && !appcat.BrokenUSB(appRoot, app) {
		info.WriteString("Статус: ⚠️ остались хвосты от прежней установки")
		if sum := appcat.LeftoverSummary(appRoot, app); sum != "" {
			info.WriteString(" (" + sum + ")")
		}
		info.WriteString(".\nИх можно убрать «🧹 Очистить хвосты» или установить приложение заново.\n")
	} else if broken[app.ID] {
		info.WriteString(brokenText)
	} else {
		fmt.Fprintln(&info, "Статус: не установлено")
	}
	for _, e := range chk.Errors {
		fmt.Fprintln(&info, "❌ "+e)
	}
	conflict := ""
	if !cur.Installed {
		conflict = appcat.ConflictInstalled("/", app)
	}
	if conflict != "" {
		fmt.Fprintf(&info, "⚠️ Конфликтует с установленным %s — вместе ставить нельзя. Сначала удалите %s.\n", conflict, conflict)
	}
	for _, w := range chk.Warnings {
		if cur.Installed && strings.Contains(w, "будет перенесено") { // предупреждение до установки
			continue
		}
		fmt.Fprintln(&info, "⚠️ "+w)
	}
	if app.Unverified != "" {
		fmt.Fprintf(&info, "ℹ️ Не проверено на железе: %s\n", app.Unverified)
	}

	var acts []core.Choice
	if !cur.Installed && chk.OK && conflict == "" {
		lbl := "⬇️ Установить"
		if chk.UseUSB {
			lbl += " (на USB + симлинки)"
		}
		acts = append(acts, core.Choice{ID: "install", Label: lbl})
	}
	if broken[app.ID] {
		for i := range acts {
			acts[i].Label, acts[i].Half = "📦 Установить заново", true
		}
		acts = append([]core.Choice{{ID: "clean", Label: "🧹 Очистить хвосты", Half: true}}, acts...)
	}
	if cur.Installed {
		acts = append(acts,
			core.Choice{ID: "update", Label: "🔄 Обновить", Half: true},
			core.Choice{ID: "uninstall", Label: "🗑 Удалить", Danger: true, Half: true},
		)
	}
	if cur.Installed && usbMount != "" && appcat.NeedsMove("/", appcat.AppPaths("/", app)) {
		acts = append(acts, core.Choice{ID: "tousb", Label: "📦 Перенести на USB"})
	}
	var later []appcat.LaterCandidate
	if cur.Installed && usbMount != "" {
		later = appcat.ExistingLaterCandidates(appRoot, app)
	}
	if len(later) > 0 {
		info.WriteString("\nПакеты, которые " + app.Name + " доустановил сам и которые лежат во встроенной памяти:\n")
		for _, c := range later {
			fmt.Fprintf(&info, "• %s (%s)\n", c.Pkg, storage.Human(uint64(c.Bytes)))
		}
		acts = append(acts, core.Choice{ID: "laterusb", Label: "📦 Перенести доустановленное на USB"})
	}
	if app.ID == "z2k" && cur.Installed {
		info.WriteString(z2kStatus("/"))
		acts = append(z2kActs("/"), acts...)
	}
	if len(acts) == 0 {
		fmt.Fprint(env.Out, info.String())
		return nil
	}
	act, err := env.UI.Choose(ctx, info.String(), acts)
	if err != nil {
		return err
	}
	if act == "clean" {
		env.SetLog()
		release, err := appcat.Begin("очистка " + app.Name)
		if err != nil {
			return err
		}
		defer release()
		var buf strings.Builder
		err = appcat.CleanBroken(ctx, appRoot, app, &buf)
		fmt.Fprint(env.Out, buf.String())
		rlog.PersistEvent("apps clean %s — %s", app.ID, map[bool]string{true: "готово", false: "ошибка"}[err == nil])
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "🧹 Хвосты %s убраны. Можно установить заново.\n", app.Name)
		return nil
	}

	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	archOut, _ := exec.CommandContext(cctx, "opkg", "print-architecture").Output()
	cancel()
	repoArch := appcat.EntwareRepoArch(string(archOut), runtime.GOARCH)
	targetUSB := ""
	if chk.UseUSB || cur.OnUSB {
		targetUSB = usbMount
	}

	if strings.HasPrefix(act, "z2k:") {
		return z2kAction(ctx, env, act)
	}
	var title string
	switch act {
	case "install":
		ok, err := env.UI.Confirm(ctx, "Установить "+app.Name+"?", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		title = "⬇️ Установка " + app.Name
	case "update":
		title = "🔄 Обновление " + app.Name
	case "tousb":
		ok, err := env.UI.Confirm(ctx, "Перенести "+app.Name+" на USB ("+usbMount+")? Службы будут остановлены на время переноса.", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		title = "📦 Перенос " + app.Name + " на USB"
	case "laterusb":
		var names []string
		for _, c := range appcat.ExistingLaterCandidates(appRoot, app) {
			names = append(names, c.Pkg)
		}
		if len(names) == 0 {
			fmt.Fprintln(env.Out, "Переносить нечего.")
			return nil
		}
		ok, err := env.UI.Confirm(ctx, "Перенести на USB ("+usbMount+") пакеты, которые "+app.Name+" доустановил сам: "+strings.Join(names, ", ")+"? На прежних местах останутся ссылки. При удалении "+app.Name+" эти пакеты тоже будут удалены.", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		env.SetLog()
		release, err := appcat.Begin("перенос доустановленных пакетов " + app.Name)
		if err != nil {
			return err
		}
		defer release()
		n, err := appcat.MoveLaterCandidates(appRoot, app, names, env.Out)
		rlog.PersistEvent("apps later to usb: %s — %d файлов", app.ID, n)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "✅ Перенесено на USB файлов: %d (%s).\n", n, strings.Join(names, ", "))
		return nil
	case "uninstall":
		ok, err := env.UI.Confirm(ctx, "Остановить и удалить "+app.Name+"?", app.ID)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		title = "🗑 Удаление " + app.Name
	default:
		return nil
	}
	env.SetLog() // журнал установки/обновления/удаления/переноса — открывать с конца
	release, err := appcat.Begin(title)
	if err != nil {
		return err
	}
	defer release()
	pctx, stop := appProgress(ctx, env.Progress, title)
	switch act {
	case "install":
		rlog.PersistEvent("apps install: %s (usb=%q)", app.ID, targetUSB)
		err = appcat.Install(pctx, "/", app, targetUSB, repoArch, env.Out)
	case "update":
		rlog.PersistEvent("apps update: %s", app.ID)
		err = appcat.Update(pctx, "/", app, targetUSB, repoArch, env.Out)
	case "tousb":
		rlog.PersistEvent("apps move to usb: %s (usb=%q)", app.ID, usbMount)
		err = appcat.MoveToUSB(pctx, "/", app, usbMount, env.Out)
	case "uninstall":
		rlog.PersistEvent("apps uninstall: %s", app.ID)
		err = appcat.Uninstall(pctx, "/", app, usbMount, env.Out)
	}
	elapsed := stop() // до итога: поздний тик не затрёт результат
	rlog.PersistEvent("apps %s: %s — %s за %s", act, app.ID, map[bool]string{true: "готово", false: fmt.Sprint(err)}[err == nil], elapsed.Round(time.Second))
	fmt.Fprint(env.Out, appResult(app, act, err == nil, elapsed))
	return err
}

// appResult — итог: где лежит приложение, сколько места осталось, какие службы работают.
func appResult(app appcat.App, act string, ok bool, elapsed time.Duration) string {
	var b strings.Builder
	b.WriteString("\n")
	if ok {
		fmt.Fprintf(&b, "✅ Готово за %d с.\n", int(elapsed.Seconds()))
	} else {
		fmt.Fprintf(&b, "❌ Не удалось (%d с).\n", int(elapsed.Seconds()))
	}
	if act != "uninstall" {
		for _, rel := range appcat.AppPaths("/", app) {
			p := "/" + rel
			if t, err := os.Readlink(p); err == nil {
				fmt.Fprintf(&b, "📍 %s → %s (USB)\n", p, t)
			} else if _, err := os.Stat(p); err == nil {
				fmt.Fprintf(&b, "📍 %s (встроенная память)\n", p)
			}
		}
	}
	if ms, err := storage.Mounts(); err == nil {
		if u, ok := storage.OptUsage(ms); ok {
			fmt.Fprintf(&b, "💾 Свободно в /opt: %s\n", storage.Human(u.Avail))
		}
	}
	if usb := findUSBDir("APPS", "RTK", "RTKUTIL", "DATA"); usb != "" {
		fmt.Fprintf(&b, "💾 Свободно на USB (%s): %s\n", usb, storage.Human(backup.FreeBytes(usb)))
	}
	if act != "uninstall" {
		var run []string
		for _, n := range app.InitNames {
			ss, _ := filepath.Glob("/opt/etc/init.d/S*" + n + "*")
			for _, s := range ss {
				run = append(run, filepath.Base(s))
			}
		}
		if len(run) > 0 {
			fmt.Fprintf(&b, "⚙️ Службы: %s\n", strings.Join(dedupStr(run), ", "))
		}
	}
	return b.String()
}

func dedupStr(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

var appTick = 2 * time.Second

// appProgressText — экран хода операции с приложением.
func appProgressText(title, stage, line string, elapsed time.Duration) string {
	var b strings.Builder
	b.WriteString("⏳ " + title + "\n")
	if stage != "" {
		b.WriteString("Этап: " + stage + "\n")
	}
	if line != "" {
		r := []rune(line)
		if len(r) > 160 {
			line = string(r[:160]) + "…"
		}
		b.WriteString("› " + line + "\n")
	}
	fmt.Fprintf(&b, "⏱ Прошло: %d с", int(elapsed.Seconds()))
	return b.String()
}

// appProgress — сразу показывает экран с названием, затем каждые appTick перерисовывает последнее состояние
// (этап + последняя строка вывода + время), даже если вывода нет. stop() останавливает тикер и ждёт его.
func appProgress(ctx context.Context, show func(string), title string) (context.Context, func() time.Duration) {
	start := time.Now()
	if show == nil {
		return ctx, func() time.Duration { return time.Since(start) }
	}
	var mu sync.Mutex
	stage, line := "Подготовка…", ""
	draw := func() {
		mu.Lock()
		t := appProgressText(title, stage, line, time.Since(start))
		mu.Unlock()
		show(t)
	}
	draw()
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(appTick)
		defer tk.Stop()
		for {
			select {
			case <-quit:
				return
			case <-tk.C:
				draw()
			}
		}
	}()
	rep := func(s, l string) {
		mu.Lock()
		if s != "" {
			stage, line = s, ""
		}
		if l != "" {
			line = l
		}
		mu.Unlock()
	}
	var once sync.Once
	return appcat.WithReporter(ctx, rep), func() time.Duration {
		once.Do(func() { close(quit); <-done })
		return time.Since(start)
	}
}

// lanIP — адрес роутера в домашней сети (первый частный IPv4).
func lanIP() string {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	best := ""
	for _, a := range as {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() || !ipn.IP.IsPrivate() {
			continue
		}
		if ip := ipn.IP.String(); best == "" || strings.HasPrefix(ip, "192.168.") && !strings.HasPrefix(best, "192.168.") {
			best = ip
		}
	}
	return best
}

// z2kStatus — блок состояния z2k для карточки.
func z2kStatus(root string) string {
	var b strings.Builder
	b.WriteString("\nСлужбы z2k:\n")
	for _, s := range appcat.Z2KServices(root) {
		m := "⚪"
		if s.Running {
			m = "🟢"
		}
		fmt.Fprintf(&b, "%s %s\n", m, s.Name)
	}
	// Без путей с «/» в начале: в Telegram они превращаются в ложные команды.
	if t, err := os.Readlink(filepath.Join(root, "opt/zapret2")); err == nil {
		lbl := "USB"
		if i := strings.Index(t, "/tmp/mnt/"); i >= 0 {
			if f := strings.SplitN(t[i+len("/tmp/mnt/"):], "/", 2); f[0] != "" {
				lbl = "USB «" + f[0] + "»"
			}
		}
		fmt.Fprintf(&b, "📍 Файлы z2k: на %s\n", lbl)
	} else {
		b.WriteString("📍 Файлы z2k: во встроенной памяти\n")
	}
	p := appcat.ReadZ2KPanel(root)
	switch {
	case !p.Installed:
		b.WriteString("🌐 Веб-панель: не установлена (ставится отдельно)\n")
	case p.Running:
		fmt.Fprintf(&b, "🌐 Веб-панель: 🟢 %s · вход: %s\n", p.URL(lanIP()), p.Access())
	default:
		fmt.Fprintf(&b, "🌐 Веб-панель: ⚪ остановлена (%s)\n", p.URL(lanIP()))
	}
	return b.String()
}

// z2kActs — кнопки управления z2k, по две в ряд.
func z2kActs(root string) []core.Choice {
	acts := []core.Choice{{ID: "z2k:restart", Label: "🔄 Перезапуск z2k", Half: true}, {ID: "z2k:geo", Label: "📥 Обновить geosite", Half: true}}
	p := appcat.ReadZ2KPanel(root)
	if !p.Installed {
		return append(acts, core.Choice{ID: "z2k:wpinstall", Label: "🌐 Установить веб-панель"})
	}
	return append(acts,
		core.Choice{ID: "z2k:wpinfo", Label: "🔑 Панель и вход", Half: true},
		core.Choice{ID: "z2k:wprestart", Label: "🔄 Рестарт панели", Half: true},
		z2kAuthChoice(p),
		core.Choice{ID: "z2k:wpremove", Label: "🗑 Удал. панель", Danger: true, Half: true})
}

func z2kAuthChoice(p appcat.Z2KPanel) core.Choice {
	if p.Auth {
		return core.Choice{ID: "z2k:wpauthoff", Label: "🔓 Отключить пароль", Half: true}
	}
	return core.Choice{ID: "z2k:wpauthon", Label: "🔐 Включить пароль", Half: true}
}

// z2kPanelText — экран «Веб-панель и вход» (секретов нет: свой пароль у панели не заводится).
func z2kPanelText(p appcat.Z2KPanel, lan string) string {
	state := "работает"
	if !p.Running {
		state = "остановлена"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🌐 Веб-панель z2k (%s)\nАдрес в домашней сети: %s\nСнаружи: «Удалённый доступ» → «Веб-панель z2k».\n\n", state, p.URL(lan))
	if p.Auth {
		b.WriteString("🔐 Вход по паролю: включён.\nЛогин и пароль — те же, что у веб-интерфейса роутера (учётка с доступом к веб-интерфейсу). Отдельного пароля у панели нет.\n")
	} else {
		b.WriteString("🔓 Вход по паролю: выключен — панель открыта всем в домашней сети.\nВключите, и панель будет спрашивать логин и пароль от веб-интерфейса роутера.\n")
	}
	return b.String()
}

var z2kRoot = "/"

// appRoot — корень ФС для проверок каталога (подменяется в тестах).
var appRoot = "/"

const brokenText = "Статус: ⚠️ файлы на USB пропали (флешка отключена, отформатирована или повреждена).\n" +
	"Во встроенной памяти остались только ссылки и скрипты запуска — их можно убрать «🧹 Очистить хвосты» или установить приложение заново.\n"

// z2kAction — действие с z2k: подтверждение (где нужно), занятие слота, живой ход, проверенный итог.
func z2kAction(ctx context.Context, env *core.Env, act string) error {
	root := z2kRoot
	if act == "z2k:wpinfo" {
		p := appcat.ReadZ2KPanel(root)
		if !p.Installed {
			return fmt.Errorf("веб-панель z2k не установлена")
		}
		// Секретов нет: панель либо без входа, либо спрашивает учётку роутера — ничего не логируется.
		text := z2kPanelText(p, lanIP())
		if env.UI == nil {
			fmt.Fprint(env.Out, text)
			return nil
		}
		next, err := env.UI.Choose(ctx, text, []core.Choice{z2kAuthChoice(p), {ID: "z2k:wprestart", Label: "🔄 Рестарт панели", Half: true}})
		if err != nil {
			return err
		}
		return z2kAction(ctx, env, next)
	}
	if act == "z2k:wpauthon" || act == "z2k:wpauthoff" {
		on := act == "z2k:wpauthon"
		release, err := appcat.Begin("вход в веб-панель z2k")
		if err != nil {
			return err
		}
		defer release()
		var buf strings.Builder
		err = appcat.Z2KPanelSetAuth(ctx, root, on, &buf)
		rlog.PersistEvent("apps %s — %s", act, map[bool]string{true: "готово", false: "ошибка"}[err == nil])
		if err != nil {
			return fmt.Errorf("не удалось переключить вход: %w", err)
		}
		if on {
			fmt.Fprintln(env.Out, "🔐 Вход по паролю включён. Логин и пароль — от веб-интерфейса роутера. Открытые сессии сброшены.")
		} else {
			fmt.Fprintln(env.Out, "🔓 Вход по паролю выключен, сессии сброшены. Панель открыта всем в домашней сети.")
		}
		return nil
	}
	titles := map[string]string{
		"z2k:restart": "🔄 Перезапуск z2k", "z2k:geo": "📥 Обновление geosite",
		"z2k:wpinstall": "🌐 Установка веб-панели z2k", "z2k:wprestart": "🔄 Перезапуск веб-панели z2k", "z2k:wpremove": "🗑 Удаление веб-панели z2k",
	}
	title, ok := titles[act]
	if !ok {
		return fmt.Errorf("неизвестное действие %q", act)
	}
	switch act {
	case "z2k:wpinstall":
		ok, err := env.UI.Confirm(ctx, "Установить веб-панель z2k? Будут установлены lighttpd и lighttpd-mod-cgi во встроенную память (≈0,6 МиБ), панель — порт 8088 в домашней сети.", "z2k-webpanel")
		if err != nil || !ok {
			return core.ErrCancelled
		}
	case "z2k:wpremove":
		ok, err := env.UI.Confirm(ctx, "Удалить веб-панель z2k?", "z2k-webpanel")
		if err != nil || !ok {
			return core.ErrCancelled
		}
	}
	env.SetLog()
	release, err := appcat.Begin(title)
	if err != nil {
		return err
	}
	defer release()
	pctx, stop := appProgress(ctx, env.Progress, title)
	var buf strings.Builder
	switch act {
	case "z2k:restart":
		err = appcat.Z2KRestart(pctx, root, &buf)
	case "z2k:geo":
		err = appcat.Z2KGeosite(pctx, root, &buf)
	case "z2k:wpinstall":
		err = appcat.Z2KPanelInstall(pctx, root, &buf)
	case "z2k:wprestart":
		err = appcat.Z2KPanelRestart(pctx, root, &buf)
	case "z2k:wpremove":
		err = appcat.Z2KPanelRemove(pctx, root, &buf)
	}
	elapsed := stop()
	rlog.PersistEvent("apps %s — %s за %s", act, map[bool]string{true: "готово", false: "ошибка"}[err == nil], elapsed.Round(time.Second))
	if log := strings.TrimSpace(buf.String()); log != "" {
		r := []rune(log)
		if len(r) > 1500 {
			log = "…" + string(r[len(r)-1500:])
		}
		fmt.Fprintln(env.Out, log)
	}
	if err == nil {
		fmt.Fprintf(env.Out, "\n✅ Готово за %d с.\n", int(elapsed.Seconds()))
	} else {
		fmt.Fprintf(env.Out, "\n❌ Не удалось за %d с.\n", int(elapsed.Seconds()))
	}
	fmt.Fprint(env.Out, z2kStatus(root))
	return err
}
