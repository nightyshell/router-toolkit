//go:build !no_remote

package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/rotnotify"
	"github.com/nightyshell/router-toolkit/internal/tunnel"
	"github.com/nightyshell/router-toolkit/internal/tz"
	"github.com/nightyshell/router-toolkit/internal/webproxy"
)

// Открытый доступ через туннели: один прокси с ключом перед приложением и несколько туннелей к нему
// одновременно (по одному на провайдера). Из России часть сервисов может не открываться — поэтому ссылок
// несколько, и пользователь берёт ту, что открылась. Каждый туннель живёт и перезапускается отдельно.

type linkState int

const (
	linkQueued   linkState = iota // ждёт свободного места (tunnel.max)
	linkStarting                  // клиент запущен, ждём адрес и проверку снаружи
	linkUp                        // адрес получен и отвечает
	linkFailed                    // не поднялся (причина в Why)
)

const (
	openDeadline  = 100 * time.Second // сколько команда «открыть доступ» ждёт остальные ссылки
	startWait     = 60 * time.Second
	reachableWait = 45 * time.Second
)

type link struct {
	P       tunnel.Provider
	S       *tunnel.Session
	State   linkState
	Why     string // почему не поднялся (простыми словами)
	Note    string // мягкая пометка («адрес только что создан…»)
	Fails   int    // подряд неудачных проверок снаружи
	Retries int
	Since   time.Time

	retryAt   time.Time   // когда следующая автоматическая попытка (после неудачи)
	retryT    *time.Timer // таймер этой попытки
	gaveUp    bool        // попытки исчерпаны (1, 3, 10 мин) — дальше только вручную «Обновить»
	held      bool        // место в sem занято этим туннелем
	lastError string      // техническая причина для журнала (без ключей)
	died      bool        // работал и перестал открываться снаружи (в сообщении ❌, даже пока перезапускается)
}

type access struct {
	App    string
	Title  string
	Port   int
	Proxy  *webproxy.Proxy
	Expiry time.Time
	Links  []*link // в порядке приоритета
	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{} // свободные места под одновременные туннели
	wake   chan struct{} // что-то изменилось (для обновления сообщения)
	env    *core.Env

	screen   core.Screen // сообщение бота (в этом процессе)
	chat     int64       // …или сохранённые id сообщения (после перезапуска демона)
	msg      int64
	target   string // адрес приложения, на который смотрит прокси (для восстановления)
	restored bool
	direct   *directInfo        // «прямой» доступ по белому IP (remote.direct = true)
	rot      *rotnotify.Tracker // смена адресов → одно тихое уведомление
}

var (
	tunMu    sync.Mutex
	accesses = map[string]*access{} // app -> доступ (живёт в процессе демона)
	depsMu   sync.Mutex             // opkg не любит параллельные запуски
)

func (a *access) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// link-URL с ключом (вызывать под tunMu).
func (a *access) url(l *link) string {
	if l.S == nil {
		return ""
	}
	return a.Proxy.AccessURL(l.S.URL)
}

func maxTunnels(env *core.Env) int {
	def := max(len(tunnel.IDs()), 4)
	n, err := strconv.Atoi(env.Cfg.Str("tunnel.max", strconv.Itoa(def)))
	if err != nil || n < 1 {
		return def
	}
	return n
}

// openTunnels запускает туннели всех провайдеров к прокси приложения. Возвращает сразу; ход дел — a.wake.
func openTunnels(env *core.Env, app, title string, port int, px *webproxy.Proxy, exp time.Time) *access {
	bindCloudPub(env)
	order := tunnelOrder(env)
	ctx, cancel := context.WithCancel(context.Background())
	a := &access{App: app, Title: title, Port: port, Proxy: px, Expiry: exp, ctx: ctx, cancel: cancel,
		sem: make(chan struct{}, maxTunnels(env)), wake: make(chan struct{}, 1), env: env}
	for _, id := range order {
		if p, ok := tunnel.Find(id); ok {
			a.Links = append(a.Links, &link{P: p, State: linkQueued, Since: time.Now()})
		}
	}
	tunMu.Lock()
	dropApp(app)
	accesses[app] = a
	tunMu.Unlock()
	safe.Go("access", func() { a.launch() })
	return a
}

// launch занимает места строго по порядку приоритета: при tunnel.max меньше числа провайдеров
// следующие ждут, пока предыдущий не упадёт, и запускаются в том же порядке.
func (a *access) launch() {
	for _, l := range a.Links {
		select {
		case a.sem <- struct{}{}:
		case <-a.ctx.Done():
			return
		}
		tunMu.Lock()
		l.State, l.Since = linkStarting, time.Now() // место занято: этот туннель следующий
		tunMu.Unlock()
		tunMu.Lock()
		l.held = true
		tunMu.Unlock()
		go func(l *link) {
			defer safe.Recover("rtk/access")
			if !a.bring(l) {
				a.release(l)
			}
		}(l)
	}
}

// release освобождает место туннеля (один раз).
func (a *access) release(l *link) {
	tunMu.Lock()
	held := l.held
	l.held = false
	tunMu.Unlock()
	if held {
		<-a.sem
	}
}

// bring поднимает один туннель; true — поднялся (место остаётся занятым, пока туннель жив).
func (a *access) bring(l *link) bool {
	tunMu.Lock()
	l.State, l.Why, l.Note, l.Fails, l.Since = linkStarting, "", "", 0, time.Now()
	tunMu.Unlock()
	a.poke()
	s, note, err := a.start(l.P)
	tunMu.Lock()
	defer tunMu.Unlock()
	defer a.poke()
	if err == nil && a.ctx.Err() != nil { // пока поднимали, доступ закрыли
		s.Stop()
		return false
	}
	if err != nil {
		l.State, l.Why, l.S = linkFailed, tunnel.Short(err), nil
		l.lastError = err.Error()
		rlog.Repeat("tun-up:"+a.App+"/"+l.P.ID, fmt.Sprintf("туннель %s/%s не поднялся: %s", a.App, l.P.ID, rlog.ShortErr(redactErr(err))))
		a.scheduleRetry(l)
		return false
	}
	l.S, l.State, l.Note, l.died = s, linkUp, note, false
	l.Retries, l.gaveUp, l.retryAt = 0, false, time.Time{}
	if l.retryT != nil {
		l.retryT.Stop()
		l.retryT = nil
	}
	rlog.RepeatReset("tun-up:" + a.App + "/" + l.P.ID)
	log.Printf("туннель %s/%s поднят за %s: %s", a.App, l.P.ID, s.Took.Round(time.Second), hostOf(s.URL))
	return true
}

// start: зависимости → запуск клиента → проверка адреса снаружи (свой резолвер, до 45 с).
func (a *access) start(p tunnel.Provider) (*tunnel.Session, string, error) {
	depsMu.Lock()
	err := ensureTunnelDeps(a.ctx, p, io.Discard)
	depsMu.Unlock()
	if err != nil {
		return nil, "", err
	}
	s, err := tunnel.Start(a.ctx, p, a.Proxy.Port, startWait)
	if err != nil {
		return nil, "", err
	}
	verified, err := tunnel.WaitReachable(a.ctx, s, reachableWait)
	if err != nil {
		s.Stop()
		return nil, "", err
	}
	note := ""
	if !verified {
		note = "адрес только что создан и ещё не везде виден — если сразу не откроется, подождите минуту"
	}
	return s, note, nil
}

// settled — запуск закончен: никто не стартует, а те, кто ждёт места (tunnel.max), его не дождутся,
// пока работающие туннели живы.
func (a *access) settled() bool {
	queued := false
	for _, l := range a.Links {
		switch l.State {
		case linkStarting:
			return false
		case linkQueued:
			queued = true
		}
	}
	return !queued || len(a.sem) == cap(a.sem)
}

func (a *access) upCount() int {
	n := 0
	for _, l := range a.Links {
		if l.State == linkUp {
			n++
		}
	}
	return n
}

// dropApp останавливает все туннели и прокси приложения (вызывать под tunMu).
func dropApp(app string) {
	a := accesses[app]
	if a == nil {
		return
	}
	a.cancel()
	a.rot.Stop()
	for _, l := range a.Links {
		l.S.Stop()
	}
	a.stopDirect()
	if a.Proxy != nil {
		a.Proxy.Close()
	}
	for _, l := range a.Links {
		if l.retryT != nil {
			l.retryT.Stop()
		}
	}
	delete(accesses, app)
	if !stopping {
		saveAccesses()
	}
}

// stopTunnels — при остановке демона гасим дочерние процессы туннелей.
// Состояние сохраняется заранее (persistBeforeStop), чтобы после перезапуска поднять доступы снова.
func stopTunnels() {
	tunMu.Lock()
	defer tunMu.Unlock()
	stopping = true
	saveAccesses()
	for app := range accesses {
		dropApp(app)
	}
}

var stopping bool // демон останавливается: не стирать сохранённые доступы

// watchTunnels — сторожок: каждый туннель проверяется и перезапускается отдельно. Умерший процесс или два
// подряд молчания снаружи → перезапуск только этого туннеля (адрес у него сменится). Упавшие при запуске
// получают ещё несколько попыток. Доступ закрывается сам, когда не осталось ни одного живого туннеля.
func watchTunnels(ctx context.Context) {
	if updatePaused() { // идёт обновление rtk: туннели не перезапускаем и не закрываем
		return
	}
	type job struct {
		a *access
		l *link
		s *tunnel.Session
	}
	tunMu.Lock()
	var probes []job
	for _, a := range accesses {
		for _, l := range a.Links {
			if l.State == linkUp {
				probes = append(probes, job{a, l, l.S})
			}
		}
	}
	tunMu.Unlock()
	var wg sync.WaitGroup
	for _, j := range probes {
		wg.Add(1)
		go func(j job) {
			defer safe.Recover("rtk/access")
			defer wg.Done()
			dead := !j.s.Alive()
			if !dead {
				pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, err := j.s.Probe(pctx, nil)
				cancel()
				tunMu.Lock()
				if err != nil {
					j.l.Fails++
					if errors.Is(err, tunnel.ErrDead) {
						j.l.Fails = 2 // явный ответ сервиса «туннеля нет» (502/503/504/530) — достаточно одной проверки
					}
					rlog.Repeat("tun-probe:"+j.a.App+"/"+j.l.P.ID, fmt.Sprintf("туннель %s/%s (%s) не отвечает: %s", j.a.App, j.l.P.ID, hostOf(j.s.URL), rlog.ShortErr(redactErr(err))))
				} else {
					j.l.Fails = 0
				}
				dead = j.l.Fails >= 2
				tunMu.Unlock()
			}
			if !dead {
				return
			}
			tunMu.Lock()
			if j.l.S != j.s || j.l.State != linkUp || j.a.ctx.Err() != nil {
				tunMu.Unlock()
				return
			}
			// Помечаем ❌ в сообщении и пробуем поднять заново сразу; если не выйдет — повторы через 1, 3, 10 мин.
			j.l.State = linkFailed
			j.l.died = true
			j.l.Why = "ссылка перестала открываться снаружи"
			if !j.s.Alive() {
				j.l.Why = "процесс туннеля завершился"
			}
			j.l.S = nil
			tunMu.Unlock()
			log.Printf("туннель %s/%s: %s — перезапускаю", j.a.App, j.l.P.ID, j.l.Why)
			j.s.Stop()
			j.a.poke()
			if !j.a.bring(j.l) {
				j.a.release(j.l)
			}
		}(j)
	}
	wg.Wait()
	// Упавшие при запуске туннели повторяются по своему расписанию (1, 3, 10 мин), см. scheduleRetry.
}

// ---------- сообщение для пользователя ----------

type linkView struct {
	Name, URL, Why, Note, Limits, Retry string
	Extra                               string // пароль loca.lt и т.п. — рядом со ссылкой
	Plain                               bool   // http без шифрования
	RF                                  bool   // сервис в России (открывается из РФ без VPN)
	State                               linkState
	Died                                bool
}

func viewOf(a *access) []linkView {
	var v []linkView
	for _, l := range a.Links {
		lv := linkView{Name: l.P.Name(), RF: l.P.RF, State: l.State, Died: l.died, Why: l.Why, Note: l.Note, Limits: l.P.Limits, Retry: retryText(l)}
		if l.State == linkUp {
			lv.URL = a.url(l)
			lv.Plain = l.P.Plain
			if l.S != nil {
				lv.Extra = l.S.Extra
			}
		}
		v = append(v, lv)
	}
	return v
}

// renderAccess — текст сообщения со всеми ссылками. final=false — промежуточный (запуск ещё идёт).
func renderAccess(title string, exp time.Time, gate bool, v []linkView, final bool) string {
	var b strings.Builder
	up := 0
	for _, l := range v {
		if l.State == linkUp {
			up++
		}
	}
	if up == 0 && !final {
		fmt.Fprintf(&b, "⏳ Открываю доступ: %s…\n", title)
	} else {
		fmt.Fprintf(&b, "✅ Доступ открыт: %s\nДействует до %s\n", title, tz.Label(exp))
	}
	rf := false // среди провайдеров есть российский (CloudPub подключён)
	for _, l := range v {
		rf = rf || l.RF
	}
	if up > 0 {
		if rf {
			b.WriteString("\nОдна и та же страница по нескольким ссылкам. Из России открывайте 🇷🇺 CloudPub; остальные сервисы зарубежные — из России они обычно открываются только через VPN:\n")
		} else {
			b.WriteString("\nОдна и та же страница по нескольким ссылкам — откройте любую, какая откроется у вас:\n")
		}
		n := 0
		for _, l := range v {
			if l.State != linkUp {
				continue
			}
			n++
			name := l.Name
			if l.RF {
				name += " — работает из РФ"
			}
			fmt.Fprintf(&b, "\n%d. ✅ %s\n%s\n", n, name, l.URL)
			if l.Plain {
				b.WriteString("⚠️ без шифрования (http): ключ и страница идут открытым текстом — только для проверки\n")
			}
			if l.Extra != "" {
				b.WriteString("🔐 " + l.Extra + "\n")
			}
		}
	}
	var rest []string
	for _, l := range v {
		switch l.State {
		case linkQueued:
			if final {
				rest = append(rest, "💤 "+l.Name+" — в запасе: включится, если один из работающих откажет (лимит tunnel.max)")
			} else {
				rest = append(rest, "⏳ "+l.Name+" — ждёт очереди")
			}
		case linkStarting:
			if l.Died {
				rest = append(rest, "❌ "+l.Name+" — "+l.Why+", перезапускаю…")
			} else {
				rest = append(rest, "⏳ "+l.Name+" — запускается…")
			}
		case linkFailed:
			line := "❌ " + l.Name + " — не поднялся: " + l.Why
			if l.Retry != "" {
				line += " (" + l.Retry + ")"
			}
			rest = append(rest, line)
		}
	}
	if len(rest) > 0 {
		b.WriteString("\n" + strings.Join(rest, "\n") + "\n")
	}
	if final && up > 0 {
		var notes []string
		for _, l := range v {
			if l.State == linkUp && l.Limits != "" {
				notes = append(notes, "• "+l.Name+": "+l.Limits)
			}
			if l.State == linkUp && l.Note != "" {
				notes = append(notes, "• "+l.Name+": "+l.Note)
			}
		}
		if len(notes) > 0 {
			b.WriteString("\nОсобенности:\n" + strings.Join(notes, "\n") + "\n")
		}
		if gate {
			b.WriteString("\n🔑 Во всех ссылках один и тот же ключ доступа: без него адрес ничего не покажет, случайный посетитель дальше заглушки не попадёт. " +
				"Откройте ссылку целиком один раз — браузер запомнит ключ. Не пересылайте её. Сам веб-интерфейс всё равно просит ваш логин и пароль.\n")
		} else {
			b.WriteString("\n⚠️ Ключ доступа выключен (remote.gate = false): адрес открыт всем, кто его знает. Защищает только пароль приложения.\n")
		}
		b.WriteString("\nЕсли ссылка перестанет открываться, сторожок перезапустит этот туннель — актуальные адреса в «Открытые доступы».")
	}
	if final && !rf {
		b.WriteString("\n\n🇷🇺 Из России эти (зарубежные) ссылки обычно не открываются без VPN. Подключите CloudPub — он работает из РФ: «🔓 Удалённый доступ» → «🇷🇺 Подключить CloudPub».")
	}
	return strings.TrimRight(b.String(), "\n")
}

// waitOpen показывает ход запуска (env.Progress) и ждёт, пока все туннели закончат или выйдет время.
func waitOpen(ctx context.Context, env *core.Env, a *access, gate bool) string {
	deadline := time.NewTimer(openDeadline)
	defer deadline.Stop()
	show := func(final bool) string {
		tunMu.Lock()
		v := viewOf(a)
		d := a.directText()
		tunMu.Unlock()
		return renderAccess(a.Title, a.Expiry, gate, v, final) + d
	}
	for {
		tunMu.Lock()
		done := a.settled()
		tunMu.Unlock()
		if done {
			return show(true)
		}
		if hs, ok := env.Screen.(htmlScreen); ok {
			tunMu.Lock()
			v := viewOf(a)
			dv := a.directHTML()
			tunMu.Unlock()
			hs.UpdateHTML(renderAccessHTML(a.Title, a.Expiry, gate, v, false, dv), append(accessLinkRows(v, dv.URL), accessButtons(a.App)...))
		} else if env.Screen != nil {
			env.Screen.Update(show(false), accessButtons(a.App))
		} else if env.Progress != nil {
			env.Progress(show(false))
		}
		select {
		case <-a.wake:
			time.Sleep(700 * time.Millisecond) // собрать пачку изменений в одно обновление сообщения
		case <-deadline.C:
			return show(true)
		case <-ctx.Done():
			return show(true)
		}
	}
}

// accessSummary — построчное описание для «Открытые доступы» и CLI.
func (a *access) summary() []string {
	var out []string
	for _, l := range a.Links {
		switch l.State {
		case linkUp:
			out = append(out, l.P.ID+": "+a.url(l))
		case linkFailed:
			out = append(out, l.P.ID+": не поднялся ("+l.Why+")")
		default:
			out = append(out, l.P.ID+": запускается…")
		}
	}
	return out
}

// ---------- измерение памяти (для access-test) ----------

func rssKB(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "VmRSS:") {
			f := strings.Fields(ln)
			if len(f) >= 2 {
				n, _ := strconv.Atoi(f[1])
				return n
			}
		}
	}
	return 0
}

var errNoTunnels = errors.New("не получилось открыть доступ ни одним способом")

// failReasons — «провайдер: причина» для сообщения об ошибке.
func failReasons(v []linkView) string {
	var r []string
	for _, l := range v {
		if l.State == linkFailed {
			r = append(r, l.Name+" — "+l.Why)
		}
	}
	return strings.Join(r, "; ")
}

// retryText — когда будет следующая автоматическая попытка.
func retryText(l *link) string {
	if l.State != linkFailed {
		return ""
	}
	if l.gaveUp {
		return "автоповторы закончились — нажмите «Обновить»"
	}
	if l.retryAt.IsZero() {
		return ""
	}
	d := time.Until(l.retryAt)
	if d < time.Minute {
		return "повтор меньше чем через минуту"
	}
	return fmt.Sprintf("повтор через %d мин", int(d.Round(time.Minute)/time.Minute))
}
