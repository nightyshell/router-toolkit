package main

// «🛠 Доступ для отладки»: временный SSH-доступ к роутеру для помощника (человека или ИИ-агента), чей публичный
// ключ владелец добавил в боте. Встроенный SSH-сервер (internal/debugssh) слушает 127.0.0.1 только пока сессия
// открыта; наружу его выводят pinggy (TCP, встроенный клиент), cloudflared (если установлен) и bore.pub.
//
// Состояние — /opt/var/run/rtk-debug.json (tmpfs): переживает перезапуск демона, но не перезагрузку. Его же
// пишет CLI (`rtk debug open/close`), а демон раз в несколько секунд сверяется с ним — так бот и CLI
// управляют одной и той же сессией в процессе демона.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/debugssh"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
	"github.com/nightyshell/router-toolkit/internal/tz"
	"golang.org/x/crypto/ssh"
)

var (
	debugStatePath = "/opt/var/run/rtk-debug.json"
	debugHostKey   = debugssh.HostKeyPath
	debugKeysPath  = debugssh.KeysPath
)

type debugAddr struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Port int    `json:"port,omitempty"` // 0 — через cloudflared access
}

type debugState struct {
	Open    bool        `json:"open"`
	Opened  time.Time   `json:"opened"`
	Expiry  time.Time   `json:"expiry"` // нулевое — до закрытия
	Chat    int64       `json:"chat,omitempty"`
	Msg     int64       `json:"msg,omitempty"`
	HostFP  string      `json:"host_fp,omitempty"`
	Addrs   []debugAddr `json:"addrs,omitempty"`
	Pending []string    `json:"pending,omitempty"` // что ещё поднимается / не поднялось
	Logins  int         `json:"logins,omitempty"`
	Local   int         `json:"local_port,omitempty"` // порт встроенного SSH на 127.0.0.1 роутера
}

func loadDebug() debugState {
	var st debugState
	if b, err := os.ReadFile(debugStatePath); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

func saveDebug(st debugState) error {
	b, _ := json.MarshalIndent(st, "", " ")
	os.MkdirAll(dirOf(debugStatePath), 0o755)
	tmp := debugStatePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, debugStatePath)
}

func dirOf(p string) string {
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return "."
}

// ---------- сессия в демоне ----------

type debugRun struct {
	srv  *debugssh.Server
	ctx  context.Context
	stop context.CancelFunc
	mu   sync.Mutex
	exps map[string]*debugExp
}

type debugExp struct {
	addr  debugAddr
	alive func() bool
	stop  func()
	fails int
	err   string
}

var (
	dbgMu     sync.Mutex
	dbg       *debugRun
	dbgEnv    *core.Env
	dbgEdit   func(chat, msg int64, text string, buttons [][][2]string)
	dbgNotify func(text string)
	dbgInProc bool // этот процесс — демон (управляет сессией сам)
)

// setDebugBot — бот (в демоне) даёт функции правки сообщения и уведомления.
func setDebugBot(edit func(chat, msg int64, text string, buttons [][][2]string), notify func(string)) {
	dbgMu.Lock()
	dbgEdit, dbgNotify = edit, notify
	dbgMu.Unlock()
}

func debugButtons() [][][2]string {
	return [][][2]string{
		{{"🔄 Обновить", "dr:"}, {"⏳ Продлить на 1 ч", "dx:"}},
		{{"⛔ Закрыть доступ для отладки", "dc:"}},
	}
}

// debugReconcile — привести работающую сессию к состоянию из файла (вызывается демоном).
func debugReconcile() {
	st := loadDebug()
	dbgMu.Lock()
	running := dbg != nil
	dbgMu.Unlock()
	switch {
	case st.Open && !st.Expiry.IsZero() && time.Now().After(st.Expiry):
		debugShutdown("истёк срок")
	case st.Open && !running:
		if err := debugStart(); err != nil {
			log.Printf("отладка: не удалось открыть: %v", err)
			st.Open = false
			st.Pending = []string{"ошибка: " + err.Error()}
			saveDebug(st)
			debugPublishState(st, "❌ Не удалось открыть доступ для отладки: "+err.Error())
		}
	case !st.Open && running:
		debugStopRun()
		log.Printf("отладка: закрыто (командой rtk debug close)")
		debugPublishState(st, "⛔ Доступ для отладки закрыт (командой на роутере). Встроенный SSH-сервер остановлен, внешние адреса больше не работают.")
	}
}

func debugStart() error {
	if len(debugssh.LoadKeys(debugKeysPath)) == 0 {
		return errors.New("нет ни одного ключа: добавьте публичный ключ помощника в «🔑 Ключи для отладки»")
	}
	hk, err := debugssh.LoadOrCreateHostKey(debugHostKey)
	if err != nil {
		return fmt.Errorf("ключ хоста: %w", err)
	}
	debugssh.Dial = tunnel.DialHost // свой резолвер с DoH-запасом
	srv := &debugssh.Server{HostKey: hk, KeysPath: debugKeysPath, OnLogin: debugOnLogin}
	if _, err := srv.Listen(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &debugRun{srv: srv, ctx: ctx, stop: cancel, exps: map[string]*debugExp{}}
	dbgMu.Lock()
	dbg = r
	dbgMu.Unlock()
	st := loadDebug()
	st.HostFP = ssh.FingerprintSHA256(hk.PublicKey())
	st.Local = srv.Port()
	st.Addrs, st.Pending = nil, debugProviders()
	saveDebug(st)
	log.Printf("отладка: сессия открыта (SSH на 127.0.0.1:%d, до %s, ключ хоста %s)", srv.Port(), debugUntil(st), st.HostFP)
	for _, name := range debugProviders() {
		go r.bring(name)
	}
	go r.watch()
	debugPublish()
	return nil
}

func debugProviders() []string {
	p := []string{"pinggy"}
	if tunnel.HaveBinary("cloudflared") {
		p = append(p, "cloudflared")
	}
	return append(p, "bore.pub")
}

// bring поднимает один внешний адрес (с повторами 3 раза, потом раз в 5 минут).
func (r *debugRun) bring(name string) {
	for try := 0; r.ctx.Err() == nil; try++ {
		e, err := r.expose(name)
		if err == nil {
			r.mu.Lock()
			r.exps[name] = e
			r.mu.Unlock()
			log.Printf("отладка: внешний адрес %s: %s:%d", name, e.addr.Host, e.addr.Port)
			debugUpdateAddrs(r)
			return
		}
		log.Printf("отладка: %s не поднялся: %v", name, err)
		r.mu.Lock()
		r.exps[name] = &debugExp{addr: debugAddr{Name: name}, err: debugErrText(err)}
		r.mu.Unlock()
		debugUpdateAddrs(r)
		wait := 30 * time.Second
		if try >= 2 {
			wait = 5 * time.Minute
		}
		select {
		case <-time.After(wait):
		case <-r.ctx.Done():
			return
		}
	}
}

// debugErrText — короткая понятная причина для сообщения бота.
func debugErrText(err error) string {
	m := err.Error()
	switch {
	case strings.Contains(m, "dial tcp") || strings.Contains(m, "unreachable") || strings.Contains(m, "No route"):
		return "сервис недоступен с роутера — нет связи или блокировка у провайдера"
	case strings.Contains(m, "соединение с сервисом не установилось"):
		return "адрес выдан, но связь с сервисом не установилась — вероятно, блокировка у провайдера"
	}
	return tunnel.Short(err)
}

func (r *debugRun) expose(name string) (*debugExp, error) {
	switch name {
	case "pinggy":
		e, err := debugssh.StartPinggy(r.ctx, r.srv)
		if err != nil {
			return nil, err
		}
		return &debugExp{addr: debugAddr{Name: name, Host: e.Host, Port: e.Port}, alive: e.Alive, stop: e.Stop}, nil
	case "cloudflared":
		s, err := tunnel.Start(r.ctx, tunnel.CloudflaredSSH(), r.srv.Port(), 60*time.Second)
		if err != nil {
			return nil, err
		}
		u, _ := url.Parse(s.URL)
		return &debugExp{addr: debugAddr{Name: name, Host: u.Host}, alive: s.Alive, stop: s.Stop}, nil
	case "bore.pub":
		p, _ := tunnel.Find("bore.pub")
		s, err := tunnel.Start(r.ctx, p, r.srv.Port(), 30*time.Second)
		if err != nil {
			return nil, err
		}
		u, _ := url.Parse(s.URL)
		port, _ := strconv.Atoi(u.Port())
		return &debugExp{addr: debugAddr{Name: name, Host: u.Hostname(), Port: port}, alive: s.Alive, stop: s.Stop}, nil
	}
	return nil, fmt.Errorf("неизвестный способ %s", name)
}

// watch — раз в минуту: срок, живость адресов (TCP-адреса проверяются снаружи по баннеру SSH).
func (r *debugRun) watch() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
		}
		st := loadDebug()
		if !st.Expiry.IsZero() && time.Now().After(st.Expiry) {
			debugShutdown("истёк срок")
			return
		}
		r.mu.Lock()
		var dead []string
		for name, e := range r.exps {
			if e.alive == nil {
				continue
			}
			ok := e.alive()
			if ok && e.addr.Port > 0 {
				pctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
				err := debugssh.ProbeSSH(pctx, e.addr.Host, e.addr.Port)
				cancel()
				if err != nil {
					e.fails++
					ok = e.fails < 2
				} else {
					e.fails = 0
				}
			}
			if !ok {
				dead = append(dead, name)
			}
		}
		r.mu.Unlock()
		for _, name := range dead {
			r.mu.Lock()
			e := r.exps[name]
			delete(r.exps, name)
			r.mu.Unlock()
			log.Printf("отладка: адрес %s перестал отвечать — перезапускаю", name)
			if e != nil && e.stop != nil {
				e.stop()
			}
			debugUpdateAddrs(r)
			go r.bring(name)
		}
	}
}

func debugUpdateAddrs(r *debugRun) {
	r.mu.Lock()
	var addrs []debugAddr
	var pend []string
	for _, name := range debugProviders() {
		e := r.exps[name]
		switch {
		case e == nil:
			pend = append(pend, name+": поднимается…")
		case e.alive == nil:
			pend = append(pend, name+": не поднялся ("+e.err+"), повторю позже")
		default:
			addrs = append(addrs, e.addr)
		}
	}
	r.mu.Unlock()
	st := loadDebug()
	if !st.Open {
		return
	}
	st.Addrs, st.Pending = addrs, pend
	saveDebug(st)
	debugPublish()
}

func debugStopRun() {
	dbgMu.Lock()
	r := dbg
	dbg = nil
	dbgMu.Unlock()
	if r == nil {
		return
	}
	r.stop()
	r.mu.Lock()
	for _, e := range r.exps {
		if e.stop != nil {
			e.stop()
		}
	}
	r.mu.Unlock()
	r.srv.Close()
	log.Printf("отладка: сессия закрыта")
}

// debugShutdown — закрыть сессию (срок, кнопка, CLI) и сообщить в боте.
func debugShutdown(why string) {
	st := loadDebug()
	wasOpen := st.Open
	st.Open = false
	st.Addrs, st.Pending, st.Local = nil, nil, 0
	saveDebug(st)
	debugStopRun()
	if wasOpen {
		log.Printf("отладка: закрыто (%s)", why)
		debugPublishState(st, "⛔ Доступ для отладки закрыт ("+why+"). Встроенный SSH-сервер остановлен, внешние адреса больше не работают.")
	}
}

func debugOnLogin(user, fp, source string) {
	comment := ""
	for _, k := range debugssh.LoadKeys(debugKeysPath) {
		if k.Fingerprint == fp {
			comment = k.Comment
		}
	}
	st := loadDebug()
	st.Logins++
	saveDebug(st)
	dbgMu.Lock()
	n := dbgNotify
	dbgMu.Unlock()
	if n != nil {
		who := fp
		if comment != "" {
			who = "«" + comment + "» (" + fp + ")"
		}
		n(fmt.Sprintf("🛠 Вход в доступ для отладки: ключ %s, откуда %s.\nЕсли это не ваш помощник — «⚙️ Обслуживание» → «🛠 Доступ для отладки» → ⛔ Закрыть.",
			htmlEsc(who), htmlEsc(source)))
	}
}

func htmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// ---------- сообщение ----------

func debugUntil(st debugState) string {
	if st.Expiry.IsZero() {
		return "закрытия вручную"
	}
	return tz.LabelDate(st.Expiry) + " (время роутера)"
}

// debugCommands — готовые команды подключения.
func debugCommands(st debugState) []string {
	var r []string
	for _, a := range st.Addrs {
		if a.Port > 0 {
			r = append(r, fmt.Sprintf("%s:\nssh -p %d root@%s", a.Name, a.Port, a.Host))
		} else {
			r = append(r, fmt.Sprintf("%s (нужен cloudflared у подключающегося):\nssh -o ProxyCommand=\"cloudflared access ssh --hostname %%h\" root@%s", a.Name, a.Host))
		}
	}
	return r
}

func debugText(st debugState) string {
	var b strings.Builder
	if !st.Open {
		return "Доступ для отладки закрыт."
	}
	b.WriteString("🛠 Доступ для отладки открыт\n")
	fmt.Fprintf(&b, "Действует до: %s\n", debugUntil(st))
	if st.HostFP != "" {
		fmt.Fprintf(&b, "Отпечаток ключа хоста: %s\n", st.HostFP)
	}
	b.WriteString("\nПерешлите это сообщение помощнику (ИИ-агенту или специалисту), чей ключ вы добавили.\n")
	if cmds := debugCommands(st); len(cmds) > 0 {
		b.WriteString("\nКак подключиться (пользователь root, вход только по ключу; любой вариант):\n\n")
		b.WriteString(strings.Join(cmds, "\n\n") + "\n")
	} else {
		b.WriteString("\n⏳ Поднимаю внешние адреса…\n")
	}
	if len(st.Pending) > 0 {
		b.WriteString("\n" + strings.Join(st.Pending, "\n") + "\n")
	}
	if st.Local > 0 {
		fmt.Fprintf(&b, "\nЕсли у помощника уже есть другой SSH к роутеру: встроенный сервер слушает 127.0.0.1:%d на роутере "+
			"(ssh -L 2222:127.0.0.1:%d …, затем ssh -p 2222 root@127.0.0.1).\n", st.Local, st.Local)
	}
	b.WriteString("\nДля помощника: это временный SSH к роутеру Keenetic/клону (BusyBox + Entware в /opt), встроенный в rtk " +
		"(github.com/nightyshell/router-toolkit, см. AGENTS.md). Файлы: scp/sftp или `cat > файл`. Журнал: /opt/var/log/rtk.log. " +
		"Нельзя: /rci/parse и запись конфигурации через RCI, перезагрузка и операции с накопителем без согласия владельца, " +
		"вывод rtk.conf и токенов, остановка туннеля, через который вы подключены.\n")
	b.WriteString("\nКаждый вход приходит уведомлением. pinggy бесплатно держит адрес 60 минут — потом адрес сменится сам, нажмите «🔄 Обновить».")
	return b.String()
}

// debugPublish — обновить сообщение бота о сессии (в демоне).
func debugPublish() {
	st := loadDebug()
	debugPublishState(st, debugText(st))
}

func debugPublishState(st debugState, text string) {
	dbgMu.Lock()
	ed := dbgEdit
	dbgMu.Unlock()
	if ed == nil || st.Chat == 0 || st.Msg <= 0 {
		return
	}
	btns := debugButtons()
	if !st.Open {
		btns = [][][2]string{{{"🛠 Открыть снова", "w:xg:"}}, {{"⬅️ Меню", "home:"}}}
	}
	ed(st.Chat, st.Msg, text, btns)
}

// ---------- действия (бот и CLI) ----------

// debugOpen — открыть (или переоткрыть со сроком) сессию. hours=0 — до закрытия.
func debugOpen(hours int, chat, msg int64) error {
	if len(debugssh.LoadKeys(debugKeysPath)) == 0 {
		return errors.New("нет ни одного ключа: сначала добавьте публичный ключ помощника («🔑 Ключи для отладки» или `rtk debug key-add`)")
	}
	st := loadDebug()
	if !st.Open {
		st = debugState{Open: true, Opened: time.Now()}
	}
	if hours > 0 {
		st.Expiry = time.Now().Add(time.Duration(hours) * time.Hour)
	} else {
		st.Expiry = time.Time{}
	}
	if chat != 0 {
		st.Chat, st.Msg = chat, msg
	}
	if err := saveDebug(st); err != nil {
		return err
	}
	if dbgInProc {
		debugReconcile()
		debugPublish()
	}
	return nil
}

func debugExtend() {
	st := loadDebug()
	if !st.Open || st.Expiry.IsZero() {
		return
	}
	base := st.Expiry
	if base.Before(time.Now()) {
		base = time.Now()
	}
	st.Expiry = base.Add(time.Hour)
	saveDebug(st)
	log.Printf("отладка: продлено до %s", tz.LabelDate(st.Expiry))
	debugPublish()
}

// debugBind — сообщение бота, в котором показывать сессию.
func debugBind(chat, msg int64) {
	st := loadDebug()
	st.Chat, st.Msg = chat, msg
	saveDebug(st)
}

// ---------- модуль ----------

type debugMod struct{}

func init() { core.Register(debugMod{}) }

func (debugMod) Name() string { return "debug" }

func (debugMod) Commands() []core.Command {
	return []core.Command{
		{Name: "open", Help: "open [часы|0]: открыть доступ для отладки (0 — до закрытия, по умолчанию 1 ч); адреса — debug status", Run: cmdDebugOpen},
		{Name: "close", Help: "закрыть доступ для отладки", Run: cmdDebugClose},
		{Name: "status", Help: "состояние доступа для отладки и команды подключения", Run: cmdDebugStatus},
		{Name: "keys", Help: "ключи, которым разрешён вход", Run: cmdDebugKeys},
		{Name: "key-add", Help: "key-add: добавить публичный ключ (строка ssh-ed25519/ssh-rsa со стандартного ввода)", Run: cmdDebugKeyAdd},
		{Name: "key-rm", Help: "key-rm <номер|SHA256:…>: удалить ключ", Run: cmdDebugKeyRm},
	}
}

// Start: восстановление после перезапуска демона и сверка с файлом состояния (команды CLI).
func (debugMod) Start(ctx context.Context, env *core.Env) error {
	dbgMu.Lock()
	dbgInProc, dbgEnv = true, env
	dbgMu.Unlock()
	if st := loadDebug(); st.Open {
		log.Printf("отладка: демон перезапущен — восстанавливаю сессию")
	}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	debugReconcile()
	for {
		select {
		case <-ctx.Done():
			debugStopRun() // состояние оставляем: после перезапуска сессия поднимется снова
			return nil
		case <-t.C:
			debugReconcile()
		}
	}
}

func cmdDebugOpen(ctx context.Context, env *core.Env, a []string) error {
	hours := 1
	if len(a) > 0 {
		n, err := strconv.Atoi(a[0])
		if err != nil || n < 0 || n > 72 {
			return errors.New("срок — число часов 0…72 (0 — до закрытия)")
		}
		hours = n
	}
	if err := debugOpen(hours, 0, 0); err != nil {
		return err
	}
	fmt.Fprintln(env.Out, "Запрос отправлен демону; жду адреса (до 60 с)…")
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st := loadDebug()
		if !st.Open {
			return errors.New("демон не открыл сессию: " + strings.Join(st.Pending, "; "))
		}
		if len(st.Addrs) > 0 && len(st.Pending) == 0 || len(st.Addrs) > 0 && time.Until(deadline) < 20*time.Second {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return cmdDebugStatus(ctx, env, nil)
}

func cmdDebugClose(ctx context.Context, env *core.Env, _ []string) error {
	st := loadDebug()
	if !st.Open {
		fmt.Fprintln(env.Out, "Доступ для отладки уже закрыт.")
		return nil
	}
	if dbgInProc {
		debugShutdown("закрыто командой")
	} else {
		st.Open = false
		saveDebug(st)
	}
	fmt.Fprintln(env.Out, "Доступ для отладки закрыт (демон остановит сервер в течение нескольких секунд).")
	return nil
}

func cmdDebugStatus(ctx context.Context, env *core.Env, _ []string) error {
	fmt.Fprintln(env.Out, debugText(loadDebug()))
	return nil
}

func cmdDebugKeys(ctx context.Context, env *core.Env, _ []string) error {
	keys := debugssh.LoadKeys(debugKeysPath)
	if len(keys) == 0 {
		fmt.Fprintln(env.Out, "Ключей нет. Добавить: echo 'ssh-ed25519 AAAA… имя' | rtk debug key-add")
		return nil
	}
	for i, k := range keys {
		fmt.Fprintf(env.Out, "%d. %s %s %s\n", i+1, k.Type, k.Fingerprint, k.Comment)
	}
	return nil
}

func cmdDebugKeyAdd(ctx context.Context, env *core.Env, a []string) error {
	line := strings.Join(a, " ")
	if line == "" {
		l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		line = l
	}
	k, added, err := debugssh.AddKey(debugKeysPath, line)
	if err != nil {
		return err
	}
	if added {
		log.Printf("отладка: добавлен ключ %s %s", k.Fingerprint, k.Comment)
		fmt.Fprintln(env.Out, "Ключ добавлен:", k.Fingerprint, k.Comment)
	} else {
		fmt.Fprintln(env.Out, "Такой ключ уже есть:", k.Fingerprint)
	}
	return nil
}

func cmdDebugKeyRm(ctx context.Context, env *core.Env, a []string) error {
	if len(a) == 0 {
		return errors.New("укажите номер (см. debug keys) или отпечаток SHA256:…")
	}
	keys := debugssh.LoadKeys(debugKeysPath)
	fp := a[0]
	if n, err := strconv.Atoi(a[0]); err == nil {
		if n < 1 || n > len(keys) {
			return errors.New("нет ключа с таким номером")
		}
		fp = keys[n-1].Fingerprint
	}
	if err := debugssh.RemoveKey(debugKeysPath, fp); err != nil {
		return err
	}
	log.Printf("отладка: удалён ключ %s", fp)
	fmt.Fprintln(env.Out, "Удалён:", fp)
	return nil
}

// debugOwner — кто может открывать доступ: bot.owner_id, иначе единственный разрешённый пользователь.
func debugOwner(env *core.Env, chat int64) bool {
	if o, err := strconv.ParseInt(env.Cfg.Str("bot.owner_id", ""), 10, 64); err == nil && o != 0 {
		return chat == o
	}
	ul := env.Cfg.List("bot.allowed_users", nil)
	return len(ul) == 1 && ul[0] == strconv.FormatInt(chat, 10)
}
