package main

// «🛠 Доступ для отладки»: временный SSH-доступ к роутеру для помощника (человека или ИИ-агента), чей публичный
// ключ владелец добавил в боте. Встроенный SSH-сервер (internal/debugssh) слушает 127.0.0.1 только пока сессия
// открыта. Наружу: SSH поверх HTTPS (WebSocket по секретному пути /ws/<токен> на отдельном HTTP-порту, который
// публикуют HTTP-туннели: CloudPub, loca.lt, pinggy, localhost.run, cloudflared; клиент — `rtk debug connect` в
// ProxyCommand) и TCP: pinggy (встроенный клиент), cloudflared ssh:// (если установлен), bore.pub.
//
// Состояние — <runDir>/rtk-debug.json (по умолчанию /tmp/rtk-run, tmpfs; /opt/var/run на части моделей — UBIFS-флеш): переживает перезапуск демона, но не перезагрузку. Его же
// пишет CLI (`rtk debug open/close`), а демон раз в несколько секунд сверяется с ним — так бот и CLI
// управляют одной и той же сессией в процессе демона.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/cloudpub"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/debugssh"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/rotnotify"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
	"github.com/nightyshell/router-toolkit/internal/tz"
	"golang.org/x/crypto/ssh"
)

var (
	debugStatePath = filepath.Join(runDir, "rtk-debug.json")
	debugHostKey   = debugssh.HostKeyPath
	debugKeysPath  = debugssh.KeysPath
)

type debugAddr struct {
	Name string `json:"name"`
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"` // 0 — через cloudflared access
	URL  string `json:"url,omitempty"`  // SSH поверх HTTPS: https://…/ws/<токен>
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
	srv      *debugssh.Server
	httpPort int    // HTTP-порт с WebSocket-входом (для HTTP-туннелей)
	token    string // секрет пути /ws/<токен>, новый на каждую сессию
	httpStop func()
	ctx      context.Context
	stop     context.CancelFunc
	mu       sync.Mutex
	exps     map[string]*debugExp
	rot      *rotnotify.Tracker // смена адресов → одно тихое уведомление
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
	dbgShow   func(chat int64, html string, buttons [][][2]string) // экран «debug» в окне меню
	dbgNotice func(key, route, text string)                        // новость-баннер всем владельцам
	dbgLogins = map[string]*debugLoginNote{}                       // уведомления о входах: по ключу, на сессию
	dbgInProc bool                                                 // этот процесс — демон (управляет сессией сам)
)

// setDebugBot — бот (в демоне) даёт функции правки сообщения и уведомления.
func setDebugBot(show func(chat int64, html string, buttons [][][2]string), notice func(key, route, text string)) {
	dbgMu.Lock()
	dbgShow, dbgNotice = show, notice
	dbgMu.Unlock()
}

func debugButtons() [][][2]string {
	return [][][2]string{
		{{"🔄 Обновить", "dr:"}, {"⏳ Продлить на 1 ч", "dx:"}},
		{{"⛔ Закрыть доступ для отладки", "dc:"}},
		{{"◀️ Назад", "m:" + menu.Access}, {"🏠 Меню", "nm:"}},
	}
}

// debugReconcile — привести работающую сессию к состоянию из файла (вызывается демоном).
func debugReconcile() {
	if updatePaused() { // идёт обновление rtk: туннели отладки не трогаем
		return
	}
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
		rlog.PersistEvent("отладка: сессия закрыта (командой rtk debug close)")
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
	debugssh.WSDial = tunnel.DialHost
	srv := &debugssh.Server{HostKey: hk, KeysPath: debugKeysPath, OnLogin: debugOnLogin}
	if _, err := srv.Listen(); err != nil {
		return err
	}
	dbgMu.Lock()
	dbgLogins = map[string]*debugLoginNote{}
	dbgMu.Unlock()
	token := debugssh.NewToken()
	hp, hstop, err := debugssh.ServeHTTP(debugssh.WSHandler(srv, token))
	if err != nil {
		srv.Close()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &debugRun{srv: srv, httpPort: hp, token: token, httpStop: hstop, ctx: ctx, stop: cancel, exps: map[string]*debugExp{}}
	r.rot = newRotTracker(debugRotNotify)
	dbgMu.Lock()
	dbg = r
	dbgMu.Unlock()
	st := loadDebug()
	st.HostFP = ssh.FingerprintSHA256(hk.PublicKey())
	st.Local = srv.Port()
	st.Addrs, st.Pending = nil, nil
	for _, n := range debugProviders() {
		st.Pending = append(st.Pending, "⏳ "+debugLabel(n)+": поднимается…")
	}
	saveDebug(st)
	rlog.PersistEvent("отладка: сессия открыта (до %s)", debugUntil(st))
	log.Printf("отладка: сессия открыта (SSH на 127.0.0.1:%d, до %s, ключ хоста %s)", srv.Port(), debugUntil(st), st.HostFP)
	for _, name := range debugProviders() {
		safe.Go("debug", func() { r.bring(name) })
	}
	safe.Go("debug", func() { r.watch() })
	debugPublish()
	return nil
}

// debugProviders — способы вывести SSH наружу: сначала HTTPS (работает у помощников, у которых открыт только
// HTTPS, и через CloudPub — из России), потом прямой TCP.
func debugProviders() []string {
	var p []string
	dbgMu.Lock()
	env := dbgEnv
	dbgMu.Unlock()
	if env != nil && env.Cfg.Str("cloudpub.token", "") != "" {
		p = append(p, "https-cloudpub")
	}
	p = append(p, "https-loca.lt", "https-pinggy", "https-localhost.run")
	cf := cfEnabled(env) && tunnel.HaveBinary("cloudflared") // по умолчанию выключен
	if cf {
		p = append(p, "https-cloudflared")
	}
	p = append(p, "pinggy")
	if cf {
		p = append(p, "cloudflared")
	}
	return append(p, "bore.pub")
}

var debugLabels = map[string]string{
	"https-cloudpub": "🇷🇺 CloudPub (HTTPS)", "https-loca.lt": "loca.lt (HTTPS)", "https-pinggy": "pinggy (HTTPS)",
	"https-localhost.run": "localhost.run (HTTPS)", "https-cloudflared": "cloudflared (HTTPS)",
	"pinggy": "pinggy (TCP)", "cloudflared": "cloudflared (ssh://)", "bore.pub": "bore.pub (TCP)",
}

func debugLabel(name string) string {
	if l, ok := debugLabels[name]; ok {
		return l
	}
	return name
}

// bring поднимает один внешний адрес (с повторами 3 раза, потом раз в 5 минут).
func (r *debugRun) bring(name string) {
	for try := 0; r.ctx.Err() == nil; try++ {
		e, err := r.expose(name)
		if err == nil {
			r.mu.Lock()
			r.exps[name] = e
			r.mu.Unlock()
			if e.addr.URL != "" {
				u, _ := url.Parse(e.addr.URL)
				log.Printf("отладка: внешний адрес %s: https://%s/ws/… (SSH поверх WebSocket)", name, u.Host)
			} else {
				log.Printf("отладка: внешний адрес %s: %s:%d", name, e.addr.Host, e.addr.Port)
			}
			debugUpdateAddrs(r)
			return
		}
		rlog.Repeat("dbg-up:"+name, fmt.Sprintf("отладка: %s не поднялся: %s", name, rlog.ShortErr(err.Error())))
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
	if id, ok := strings.CutPrefix(name, "https-"); ok {
		p, found := tunnel.Find(id)
		if !found {
			return nil, fmt.Errorf("нет провайдера %s", id)
		}
		if id == "cloudpub" { // свой клиент: свой agent_id, кеш и имя публикации (иначе два clo выбивают друг друга)
			p.Args, p.Env, p.Prepare = cloudpub.DebugPublishArgs, cloudpub.DebugEnv, cloudpub.PrepareDebug
		}
		s, err := tunnel.Start(r.ctx, p, r.httpPort, 60*time.Second)
		if err != nil {
			return nil, err
		}
		u := strings.TrimSuffix(s.URL, "/") + "/ws/" + r.token
		pctx, cancel := context.WithTimeout(r.ctx, 25*time.Second)
		err = debugssh.ProbeWS(pctx, u)
		cancel()
		if err != nil {
			s.Stop()
			return nil, fmt.Errorf("адрес %s получен, но не отвечает: %v", s.URL, err)
		}
		return &debugExp{addr: debugAddr{Name: name, URL: u}, alive: s.Alive, stop: s.Stop}, nil
	}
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
		if updatePaused() { // идёт обновление rtk: не закрываем и не перезапускаем
			continue
		}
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
			if ok && (e.addr.Port > 0 || e.addr.URL != "") {
				pctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
				var err error
				if e.addr.URL != "" {
					err = debugssh.ProbeWS(pctx, e.addr.URL)
				} else {
					err = debugssh.ProbeSSH(pctx, e.addr.Host, e.addr.Port)
				}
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
			safe.Go("debug", func() { r.bring(name) })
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
			pend = append(pend, "⏳ "+debugLabel(name)+": поднимается…")
		case e.alive == nil:
			pend = append(pend, "❌ "+debugLabel(name)+": "+e.err+" — повторю позже")
		default:
			addrs = append(addrs, e.addr)
		}
	}
	r.mu.Unlock()
	st := loadDebug()
	if !st.Open {
		return
	}
	r.rot.Observe(debugAddrKeys(addrs))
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
	r.rot.Stop()
	if r.httpStop != nil {
		r.httpStop()
	}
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
		rlog.PersistEvent("отладка: сессия закрыта (%s)", why)
		debugPublishState(st, "⛔ Доступ для отладки закрыт ("+why+"). Встроенный SSH-сервер остановлен, внешние адреса больше не работают.")
	}
}

// debugLoginNote — сводка входов одного ключа за 30 минут («входов: N, последний в ЧЧ:ММ»): новость в баннере
// над меню (тема dbg:login) обновляется на месте, новых сообщений нет.
type debugLoginNote struct {
	sentAt time.Time
	count  int
	routes []string
}

const debugNoteEvery = 30 * time.Minute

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
	who := fp
	if comment != "" {
		who = "«" + comment + "» (" + fp + ")"
	}
	now := time.Now()
	dbgMu.Lock()
	n := dbgLogins[fp]
	if n == nil || now.Sub(n.sentAt) >= debugNoteEvery {
		n = &debugLoginNote{sentAt: now}
		dbgLogins[fp] = n
	}
	n.count++
	if !slices.Contains(n.routes, source) && len(n.routes) < 4 {
		n.routes = append(n.routes, source)
	}
	count, routes, since := n.count, strings.Join(n.routes, "; "), n.sentAt
	dbgMu.Unlock()
	debugLoginNotice(debugLoginText(who, source, routes, count, since, now))
}

// debugLoginText — новость о входах (HTML). Повторные входы обновляют ту же новость (тема dbg:login).
func debugLoginText(who, source, routes string, count int, since, now time.Time) string {
	var text string
	if count == 1 {
		text = fmt.Sprintf("🛠 <b>Вход в доступ для отладки</b>: ключ %s, %s, в %s.", htmlEsc(who), htmlEsc(source), tz.Label(now))
	} else {
		text = fmt.Sprintf("🛠 <b>Входы в доступ для отладки</b>: ключ %s — входов: %d (с %s), последний в %s. Маршруты: %s.",
			htmlEsc(who), count, tz.Label(since), tz.Label(now), htmlEsc(routes))
	}
	return text + "\nАдрес — выход туннеля, а не помощника. Не ваш помощник? ↗️ — закрыть доступ."
}

// debugLoginNotice — новость о входе всем владельцам (баннер над меню, без новых сообщений).
var debugLoginNotice = func(text string) {
	dbgMu.Lock()
	f := dbgNotice
	dbgMu.Unlock()
	if f != nil {
		f("dbg:login", "debug", text)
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

// debugClientURL — клиент rtk для подключающегося (linux amd64/arm64) из релиза этой версии.
func debugClientURL() string {
	v := version
	if !strings.HasPrefix(v, "v") {
		v = "v0.1.14-dev"
	}
	if i := strings.Index(v, "-g"); i > 0 { // git describe: v0.1.14-dev-3-gabc → v0.1.14-dev
		v = v[:strings.LastIndex(v[:i], "-")]
	}
	return "https://github.com/nightyshell/router-toolkit/releases/download/" + v + "/rtk-linux-"
}

// debugHostAlias — имя ключа хоста в known_hosts помощника (у каждого роутера своё).
func debugHostAlias(fp string) string {
	a := strings.TrimPrefix(fp, "SHA256:")
	a = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, a)
	if len(a) > 10 {
		a = a[:10]
	}
	return "rtk-" + a
}

// debugCommands — команды подключения: HTTPS (через скачанный клиент /tmp/rtk) и прямой TCP.
func debugCommands(st debugState) (https, tcp []string) {
	alias := debugHostAlias(st.HostFP)
	for _, a := range st.Addrs {
		switch {
		case a.URL != "":
			https = append(https, fmt.Sprintf("✅ %s:\nssh -o ProxyCommand='/tmp/rtk debug connect %s' -o HostKeyAlias=%s -o StrictHostKeyChecking=accept-new root@rtk",
				debugLabel(a.Name), a.URL, alias))
		case a.Port > 0:
			tcp = append(tcp, fmt.Sprintf("✅ %s: ssh -p %d root@%s", debugLabel(a.Name), a.Port, a.Host))
		default:
			tcp = append(tcp, fmt.Sprintf("✅ %s (нужен cloudflared): ssh -o ProxyCommand=\"cloudflared access ssh --hostname %%h\" root@%s", debugLabel(a.Name), a.Host))
		}
	}
	return
}

// debugClientLine — скачать клиент (один раз на машине помощника).
func debugClientLine() string {
	return "curl -fsSLo /tmp/rtk " + debugClientURL() + "$(uname -m|sed 's/x86_64/amd64/;s/aarch64/arm64/') && chmod +x /tmp/rtk"
}

// debugMaxText — запас до лимита Telegram (4096) с учётом эмодзи.
const debugMaxText = 3900

func debugText(st debugState) string {
	if !st.Open {
		return "Доступ для отладки закрыт."
	}
	var b strings.Builder
	b.WriteString("🛠 Доступ для отладки открыт до " + debugUntil(st) + "\n")
	if st.HostFP != "" {
		b.WriteString("Ключ хоста: " + st.HostFP + "\n")
	}
	b.WriteString("Перешлите помощнику, чей ключ добавлен. Пользователь root, вход только по ключу.\n")
	https, tcp := debugCommands(st)
	if len(https) > 0 {
		b.WriteString("\n🔐 Через HTTPS (HTTPS_PROXY учитывается). 1) клиент:\n" + debugClientLine() + "\n2) любой адрес:\n\n")
		b.WriteString(strings.Join(https, "\n\n") + "\n")
	}
	if len(tcp) > 0 {
		b.WriteString("\n🔌 Прямой TCP:\n" + strings.Join(tcp, "\n") + "\n")
	}
	var bad, wait []string
	for _, p := range st.Pending {
		name, _, _ := strings.Cut(strings.TrimSpace(p[strings.Index(p, " ")+1:]), ": ") // метка сама содержит «:» (ssh://)
		switch {
		case strings.HasPrefix(p, "❌"):
			bad = append(bad, name)
		default:
			wait = append(wait, name)
		}
	}
	if len(https)+len(tcp) == 0 && len(wait) > 0 {
		b.WriteString("\n⏳ Поднимаю внешние адреса…\n")
	} else if len(wait) > 0 {
		b.WriteString("\n⏳ Поднимаются: " + strings.Join(wait, ", ") + "\n")
	}
	if len(bad) > 0 {
		b.WriteString("❌ Не поднялись (повторяю): " + strings.Join(bad, ", ") + "\n")
	}
	b.WriteString("\nДля помощника: см. AGENTS.md в github.com/nightyshell/router-toolkit. Нельзя: /rci/parse и запись конфигурации через RCI, " +
		"перезагрузка и операции с накопителем без согласия владельца, вывод rtk.conf и токенов, остановка туннеля, через который вы подключены.")
	t := b.String()
	if r := []rune(t); len(r) > debugMaxText {
		t = string(r[:debugMaxText-1]) + "…"
	}
	return t
}

// debugAddrKeys — живые адреса по провайдерам (для поиска смены адреса).
func debugAddrKeys(addrs []debugAddr) map[string]string {
	m := map[string]string{}
	for _, a := range addrs {
		k := a.URL
		if k == "" {
			k = a.Host + ":" + strconv.Itoa(a.Port)
		}
		m[a.Name] = k
	}
	return m
}

// debugRotText — тихое сообщение о смене адресов: только актуальные команды.
func debugRotText(st debugState) string {
	if !st.Open {
		return ""
	}
	https, tcp := debugCommands(st)
	if len(https)+len(tcp) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("🔄 Адреса доступа для отладки обновились. Актуальные команды:\n")
	if len(https) > 0 {
		b.WriteString("\n🔐 Через HTTPS (клиент: " + debugClientLine() + "):\n\n" + strings.Join(https, "\n\n") + "\n")
	}
	if len(tcp) > 0 {
		b.WriteString("\n🔌 Прямой TCP:\n" + strings.Join(tcp, "\n") + "\n")
	}
	t := b.String()
	if r := []rune(t); len(r) > debugMaxText {
		t = string(r[:debugMaxText-1]) + "…"
	}
	return t
}

const debugRotBanner = "🔄 <b>Обновились адреса отладки</b>"

// debugRotNotify — окно сведения смен закончилось: свежие команды — новостью-баннером в окне меню
// (сообщение сессии уже обновлено на месте).
func debugRotNotify() {
	defer safe.Recover("debug/rotation")
	st := loadDebug()
	if debugRotText(st) != "" { // команды — в сообщении сессии; в баннере — коротко, ↗️ откроет «Доступ для отладки»
		postNotice(st.Chat, "rot:debug", "debug", debugRotBanner)
	}
}

// debugPublish — обновить сообщение сессии (в демоне). Правки сводятся: не чаще раза в debugPubEvery,
// последнее состояние доходит всегда (отложенной правкой). Сообщение одно на сессию — только правится.
func debugPublish() {
	dbgMu.Lock()
	if dbgPubTimer != nil { // правка уже запланирована — она возьмёт свежее состояние
		dbgMu.Unlock()
		return
	}
	wait := debugPubEvery - time.Since(dbgPubLast)
	if wait < 0 {
		wait = 0
	}
	dbgPubTimer = time.AfterFunc(wait, func() {
		defer safe.Recover("debug/publish")
		dbgMu.Lock()
		dbgPubTimer = nil
		dbgPubLast = time.Now()
		dbgMu.Unlock()
		st := loadDebug()
		if st.Open {
			debugPublishState(st, "")
		}
	})
	dbgMu.Unlock()
}

var (
	debugPubEvery = 5 * time.Second
	dbgPubTimer   *time.Timer
	dbgPubLast    time.Time
	dbgPubMu      sync.Mutex // одна правка за раз
)

// debugPublishState — экран «🛠 Доступ для отладки» в окне меню (через бота: правит окно, только если этот экран
// открыт; иначе запоминает для перехода по ссылке). text — простой текст состояния ("" — экран открытой сессии).
func debugPublishState(st debugState, text string) {
	dbgMu.Lock()
	show := dbgShow
	dbgMu.Unlock()
	if show == nil || st.Chat == 0 {
		return
	}
	var h string
	var btns [][][2]string
	if text == "" && st.Open {
		h, btns = debugHTML(st), debugButtonsFor(st)
	} else {
		h = debugCrumb + "\n\n" + htmlEsc(text)
		btns = [][][2]string{{{"🛠 Открыть снова", "w:xg:"}}, {{"◀️ Назад", "m:" + menu.Access}, {"🏠 Меню", "nm:"}}}
	}
	dbgPubMu.Lock()
	defer dbgPubMu.Unlock()
	show(st.Chat, h, btns)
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
		{Name: "connect", Help: "connect <https://…/ws/<токен>>: клиент SSH поверх HTTPS для ssh -o ProxyCommand (на машине помощника)", Run: func(context.Context, *core.Env, []string) error {
			return errors.New("используйте: ssh -o ProxyCommand='rtk debug connect <адрес>' root@rtk")
		}},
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
		safe.Go("debug/restore", func() { debugRestoredNotice(ctx, st.Chat) })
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

// ownerChatID — Telegram ID владельца: bot.owner_id, иначе единственный разрешённый пользователь, иначе 0.
func ownerChatID(env *core.Env) int64 {
	if o, err := strconv.ParseInt(env.Cfg.Str("bot.owner_id", ""), 10, 64); err == nil && o != 0 {
		return o
	}
	if ul := env.Cfg.List("bot.allowed_users", nil); len(ul) == 1 {
		if o, err := strconv.ParseInt(ul[0], 10, 64); err == nil {
			return o
		}
	}
	return 0
}

// debugOwner — кто может открывать доступ: bot.owner_id, иначе единственный разрешённый пользователь.
func debugOwner(env *core.Env, chat int64) bool {
	if o, err := strconv.ParseInt(env.Cfg.Str("bot.owner_id", ""), 10, 64); err == nil && o != 0 {
		return chat == o
	}
	ul := env.Cfg.List("bot.allowed_users", nil)
	return len(ul) == 1 && ul[0] == strconv.FormatInt(chat, 10)
}

// debugConnect — `rtk debug connect <https://…/ws/<токен>>`: SSH поверх WebSocket для ssh -o ProxyCommand.
// stdout — только поток SSH; ошибки — в stderr.
func debugConnect(args []string) int {
	if len(args) != 1 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, "использование: ssh -o ProxyCommand='rtk debug connect https://<адрес>/ws/<токен>' root@rtk\n"+
			"Учитывает HTTPS_PROXY / HTTP_PROXY / NO_PROXY.")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	c, err := debugssh.DialWS(ctx, args[0])
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "rtk debug connect:", err)
		return 1
	}
	debugssh.Pipe(c, os.Stdin, os.Stdout)
	return 0
}

// ---------- компактный экран сессии ----------

var debugCrumb = htmlEsc(menu.Breadcrumb(menu.Access)) + " › 🛠 Доступ для отладки"

// debugRestoredNotice — после перезапуска демона: новость «восстановлен» (без отдельного сообщения в чат).
// Бот поднимается чуть позже модуля — ждём его до минуты.
func debugRestoredNotice(ctx context.Context, chat int64) {
	for i := 0; i < 60 && ctx.Err() == nil; i++ {
		dbgMu.Lock()
		f := dbgNotice
		dbgMu.Unlock()
		if f != nil {
			if chat != 0 {
				f("dbg:restore", "debug", "🔄 Восстановлен доступ для отладки")
			}
			debugPublish()
			return
		}
		time.Sleep(time.Second)
	}
}

// debugHTML — экран открытой сессии: статус, ключ хоста, по строке на туннель; полная инструкция для помощника —
// в свёрнутой цитате блоком <pre> (касание копирует его целиком).
func debugHTML(st debugState) string {
	var b strings.Builder
	b.WriteString(debugCrumb + "\n\n")
	until := "до закрытия вручную"
	if !st.Expiry.IsZero() {
		until = "до " + tz.Label(st.Expiry)
	}
	b.WriteString("🛠 <b>Доступ для отладки открыт</b> — " + htmlEsc(until) + "\n")
	if st.HostFP != "" {
		b.WriteString("Ключ хоста: <code>" + htmlEsc(st.HostFP) + "</code>\n")
	}
	b.WriteString("\n")
	for _, a := range st.Addrs {
		kind := "TCP"
		if a.URL != "" {
			kind = "HTTPS"
		}
		lbl := debugLabel(a.Name)
		if !strings.Contains(lbl, "(") {
			lbl += " (" + kind + ")"
		}
		b.WriteString("✅ " + htmlEsc(lbl) + "\n")
	}
	var bad, wait []string
	for _, p := range st.Pending {
		name, _, _ := strings.Cut(strings.TrimSpace(p[strings.Index(p, " ")+1:]), ": ")
		if strings.HasPrefix(p, "❌") {
			bad = append(bad, name)
		} else {
			wait = append(wait, name)
		}
	}
	if len(st.Addrs) == 0 {
		b.WriteString("⏳ Поднимаю внешние адреса…\n")
	}
	b.WriteString("\n<blockquote expandable>")
	// Без <pre>: Telegram разрывает expandable-цитату перед <pre>, и блок вылезает развёрнутым.
	b.WriteString("Для помощника (коснитесь команды — скопируется):\n" + debugAgentHTML(debugAgentText(st)))
	if len(wait) > 0 {
		b.WriteString("\n⏳ Поднимаются: " + htmlEsc(strings.Join(wait, ", ")))
	}
	if len(bad) > 0 {
		b.WriteString("\n❌ Не поднялись (повторяю): " + htmlEsc(strings.Join(bad, ", ")))
	}
	b.WriteString("</blockquote>")
	return b.String()
}

// debugAgentText — всё, что нужно помощнику, одним текстом: клиент, команды, правила.
func debugAgentText(st debugState) string {
	var b strings.Builder
	b.WriteString("Доступ для отладки к роутеру. Пользователь root, вход только по ключу.\n")
	if st.HostFP != "" {
		b.WriteString("Ключ хоста: " + st.HostFP + "\n")
	}
	https, tcp := debugCommands(st)
	if len(https) > 0 {
		b.WriteString("\n1) клиент (HTTPS_PROXY учитывается):\n" + debugClientLine() + "\n2) любой адрес:\n\n" + strings.Join(https, "\n\n") + "\n")
	}
	if len(tcp) > 0 {
		b.WriteString("\nПрямой TCP:\n" + strings.Join(tcp, "\n") + "\n")
	}
	b.WriteString("\nПравила: AGENTS.md в github.com/nightyshell/router-toolkit. Нельзя: /rci/parse и запись конфигурации через RCI, " +
		"перезагрузка и операции с накопителем без согласия владельца, вывод rtk.conf и токенов, остановка туннеля, через который вы подключены.")
	t := b.String()
	if r := []rune(t); len(r) > 2600 { // с шапкой и баннером — в пределах 4096
		t = string(r[:2599]) + "…"
	}
	return t
}

// debugAgentHTML — текст для помощника в HTML: каждая команда (curl …, ssh …) — в <code>, остальное экранировано.
func debugAgentHTML(t string) string {
	lines := strings.Split(t, "\n")
	for i, l := range lines {
		at := -1
		for _, p := range []string{"ssh ", "curl "} {
			if strings.HasPrefix(l, p) {
				at = 0
			} else if j := strings.Index(l, ": "+p); j >= 0 && (at < 0 || j+2 < at) {
				at = j + 2
			}
		}
		if at < 0 {
			lines[i] = htmlEsc(l)
			continue
		}
		lines[i] = htmlEsc(l[:at]) + "<code>" + htmlEsc(strings.TrimSuffix(l[at:], "…")) + "</code>"
		if strings.HasSuffix(l, "…") {
			lines[i] += "…"
		}
	}
	return strings.Join(lines, "\n")
}

// debugCopyCmd — одна команда для кнопки копирования: CloudPub (HTTPS), иначе первая HTTPS, иначе TCP.
func debugCopyCmd(st debugState) string {
	c, _ := debugCopyPick(st)
	return c
}

// debugAddrCmd — команда входа через один туннель.
func debugAddrCmd(st debugState, a debugAddr) string {
	if a.URL != "" {
		return fmt.Sprintf("ssh -o ProxyCommand='/tmp/rtk debug connect %s' -o HostKeyAlias=%s -o StrictHostKeyChecking=accept-new root@rtk", a.URL, debugHostAlias(st.HostFP))
	}
	if a.Port > 0 {
		return fmt.Sprintf("ssh -p %d root@%s", a.Port, a.Host)
	}
	return ""
}

func debugCopyPick(st debugState) (string, *debugAddr) {
	cmd := func(a debugAddr) string { return debugAddrCmd(st, a) }
	var pick []debugAddr
	for _, a := range st.Addrs {
		if a.URL != "" && strings.Contains(a.Name, "cloudpub") {
			pick = append(pick, a)
		}
	}
	for _, a := range st.Addrs {
		if a.URL != "" {
			pick = append(pick, a)
		}
	}
	pick = append(pick, st.Addrs...)
	for _, a := range pick {
		if c := textx.CopyTextSafe(cmd(a)); c != "" {
			return c, &a
		}
	}
	return "", nil
}

// debugCopyAll — кнопки копирования для всех живых туннелей: CloudPub, прочие HTTPS, затем TCP;
// команды длиннее лимита copy_text пропускаются, одинаковые — схлопываются.
func debugCopyAll(st debugState) [][2]string {
	var out [][2]string
	seen := map[string]bool{}
	add := func(a debugAddr) {
		c := textx.CopyTextSafe(debugAddrCmd(st, a))
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		lbl := strings.TrimSuffix(debugLabel(a.Name), " (HTTPS)")
		if a.URL == "" && !strings.Contains(lbl, "(") {
			lbl += " (TCP)"
		}
		out = append(out, [2]string{"📋 " + lbl, "copy:" + c})
	}
	for _, a := range st.Addrs {
		if a.URL != "" && strings.Contains(a.Name, "cloudpub") {
			add(a)
		}
	}
	for _, a := range st.Addrs {
		if a.URL != "" {
			add(a)
		}
	}
	for _, a := range st.Addrs {
		add(a)
	}
	return out
}

// debugButtonsFor — кнопки экрана открытой сессии: копирование по 2 в ряд, ниже управление.
func debugButtonsFor(st debugState) [][][2]string {
	var rows [][][2]string
	cp := debugCopyAll(st)
	for i := 0; i < len(cp); i += 2 {
		rows = append(rows, cp[i:min(i+2, len(cp))])
	}
	rows = append(rows, debugButtons()...)
	return rows
}
