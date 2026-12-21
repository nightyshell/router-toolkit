//go:build !no_remote

package main

import (
	"context"
	"encoding/json"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/remote"
	"github.com/nightyshell/router-toolkit/internal/webproxy"
)

// Сохранение открытых доступов между перезапусками демона (<runDir>, по умолчанию /tmp/rtk-run — tmpfs, после перезагрузки роутера пусто).
// Хранится то, что нужно, чтобы поднять те же туннели с тем же ключом и обновить то же сообщение бота.

var accessStatePath = filepath.Join(runDir, "rtk-access.json")

type savedAccess struct {
	App     string    `json:"app"`
	Title   string    `json:"title"`
	Port    int       `json:"port"`
	Target  string    `json:"target"`
	Key     string    `json:"key,omitempty"`
	Expiry  time.Time `json:"expiry"`
	Chat    int64     `json:"chat,omitempty"`
	Msg     int64     `json:"msg,omitempty"`
	Tunnels bool      `json:"tunnels"`
}

var saveMu sync.Mutex

// saveAccesses пишет текущие доступы (вызывать под tunMu).
func saveAccesses() {
	saveMu.Lock()
	defer saveMu.Unlock()
	var list []savedAccess
	for _, a := range accesses {
		sa := savedAccess{App: a.App, Title: a.Title, Port: a.Port, Target: a.target, Expiry: a.Expiry, Chat: a.chat, Msg: a.msg, Tunnels: true}
		if a.Proxy != nil {
			sa.Key = a.Proxy.Key
		}
		if sa.Chat == 0 && a.screen != nil {
			sa.Chat, sa.Msg = a.screen.Ref()
		}
		list = append(list, sa)
	}
	if len(list) == 0 {
		os.Remove(accessStatePath)
		return
	}
	b, _ := json.Marshal(list)
	tmp := accessStatePath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, accessStatePath)
	}
}

func loadSavedAccesses() []savedAccess {
	b, err := os.ReadFile(accessStatePath)
	if err != nil {
		return nil
	}
	var list []savedAccess
	json.Unmarshal(b, &list)
	return list
}

// ---------- связь с ботом ----------

var (
	botMu   sync.Mutex
	botEdit func(chat, msg int64, text string, buttons [][][2]string)
	// botEditHTML — то же, но текст в HTML (parse_mode=HTML).
	botEditHTML func(chat, msg int64, text string, buttons [][][2]string)
)

// SetBotEditorHTML — бот сообщает, как править его сообщения HTML-текстом.
func SetBotEditorHTML(f func(chat, msg int64, text string, buttons [][][2]string)) {
	botMu.Lock()
	botEditHTML = f
	botMu.Unlock()
}

// SetBotEditor — бот сообщает, как править его сообщения (вызывается при старте бота).
func SetBotEditor(f func(chat, msg int64, text string, buttons [][][2]string)) {
	botMu.Lock()
	botEdit = f
	botMu.Unlock()
}

// accessButtons — кнопки под сообщением о доступе.
func accessButtons(app string) [][][2]string {
	return [][][2]string{
		{{"🔄 Обновить", "ar:" + app}, {"⛔ Закрыть доступ", "ac:" + app}},
		{{"◀️ Назад", "m:🔓 Удалённый доступ"}, {"🏠 Меню", "nm:"}},
	}
}

// publish обновляет сообщение бота текущим состоянием доступа.
func (a *access) publish() {
	tunMu.Lock()
	if accesses[a.App] != a { // доступ уже закрыт
		tunMu.Unlock()
		return
	}
	views := viewOf(a)
	if a.rot == nil {
		a.rot = newRotTracker(a.rotNotify)
	}
	a.rot.Observe(liveURLs(views))
	gate := a.Proxy != nil && a.Proxy.Key != ""
	final := a.settled()
	text := renderAccess(a.Title, a.Expiry, gate, views, final) + a.directText()
	dv := a.directHTML()
	htext := renderAccessHTML(a.Title, a.Expiry, gate, views, final, dv)
	if a.restored {
		text = "♻️ Бот перезапускался — доступ восстановлен, ссылки могли смениться.\n\n" + text
		htext = "♻️ Бот перезапускался — доступ восстановлен, ссылки могли смениться.\n\n" + htext
	}
	scr, chat, msg := a.screen, a.chat, a.msg
	env := a.env
	tunMu.Unlock()
	btns := accessButtons(a.App)
	if final {
		if note, row := cfOffer(env, upCount(views)); note != "" {
			text += note
			htext += esc(note)
			if row != nil {
				btns = append([][][2]string{row}, btns...)
			}
		}
	}
	hbtns := btns // ссылки — в тексте, кнопки — только управление
	if scr != nil {
		if hs, ok := scr.(htmlScreen); ok {
			hs.UpdateHTML(htext, hbtns)
		} else {
			scr.Update(text, btns)
		}
		c, m := scr.Ref()
		tunMu.Lock()
		if c != a.chat || m != a.msg {
			a.chat, a.msg = c, m
			saveAccesses()
		}
		tunMu.Unlock()
		return
	}
	botMu.Lock()
	ed, edh := botEdit, botEditHTML
	botMu.Unlock()
	showRoute(chat, accessRoute(a.App), htext, hbtns) // окно меню, если там открыт этот доступ
	if chat == 0 || msg <= 0 {
		return
	}
	if edh != nil {
		edh(chat, msg, htext, hbtns)
	} else if ed != nil {
		ed(chat, msg, text, btns)
	}
}

// liveURLs — живые ссылки по провайдерам (для поиска смены адреса).
func liveURLs(v []linkView) map[string]string {
	m := map[string]string{}
	for _, l := range v {
		if l.State == linkUp && l.URL != "" {
			m[l.Name] = l.URL
		}
	}
	return m
}

// rotNotify — окно сведения смен закончилось: свежие ссылки — новостью-баннером в окне меню (не новым сообщением).
func (a *access) rotNotify() {
	defer safe.Recover("access/rotation")
	tunMu.Lock()
	if accesses[a.App] != a {
		tunMu.Unlock()
		return
	}
	v := viewOf(a)
	text := rotHTML(a.Title, v, directView{})
	scr, chat := a.screen, a.chat
	tunMu.Unlock()
	if scr != nil {
		chat, _ = scr.Ref()
	}
	postNotice(chat, "rot:access:"+a.App, accessRoute(a.App), text)
}

// followUpdates следит за изменениями доступа и обновляет сообщение бота (пока доступ жив).
func (a *access) followUpdates() {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.wake:
		}
		time.Sleep(1200 * time.Millisecond) // собрать пачку изменений
		select {
		case <-a.wake:
		default:
		}
		a.publish()
	}
}

// ---------- повторы ----------

var retryDelays = []time.Duration{time.Minute, 3 * time.Minute, 10 * time.Minute}

// scheduleRetry планирует следующую попытку для неудавшегося туннеля (вызывать под tunMu).
func (a *access) scheduleRetry(l *link) {
	if l.retryT != nil {
		l.retryT.Stop()
		l.retryT = nil
	}
	if l.Retries >= len(retryDelays) {
		l.gaveUp = true
		l.retryAt = time.Time{}
		log.Printf("туннель %s/%s: автоповторы исчерпаны (%d)", a.App, l.P.ID, l.Retries)
		return
	}
	d := retryDelays[l.Retries]
	l.retryAt = time.Now().Add(d)
	log.Printf("туннель %s/%s: повтор через %s (попытка %d из %d)", a.App, l.P.ID, d, l.Retries+1, len(retryDelays))
	l.retryT = time.AfterFunc(d, func() { defer safe.Recover("access/retry"); a.retryNow(l, false) })
}

// retryNow повторяет запуск туннеля, если он всё ещё неудачный. manual — по кнопке «Обновить».
func (a *access) retryNow(l *link, manual bool) {
	tunMu.Lock()
	if accesses[a.App] != a || a.ctx.Err() != nil || l.State != linkFailed {
		tunMu.Unlock()
		return
	}
	select {
	case a.sem <- struct{}{}:
	default:
		// нет свободного места (tunnel.max) — проверим через минуту
		l.retryAt = time.Now().Add(time.Minute)
		if l.retryT != nil {
			l.retryT.Stop()
		}
		l.retryT = time.AfterFunc(time.Minute, func() { defer safe.Recover("access/retry"); a.retryNow(l, false) })
		tunMu.Unlock()
		return
	}
	l.held = true
	if manual {
		l.Retries, l.gaveUp = 0, false
	} else {
		l.Retries++
	}
	l.retryAt = time.Time{}
	log.Printf("туннель %s/%s: повторная попытка%s", a.App, l.P.ID, map[bool]string{true: " (кнопка «Обновить»)", false: ""}[manual])
	tunMu.Unlock()
	go func() {
		defer safe.Recover("rtk/access_persist")
		if !a.bring(l) {
			a.release(l)
		}
	}()
}

// refreshAccess — кнопка «Обновить»: перепроверить работающие туннели и сразу повторить неудавшиеся.
func refreshAccess(app string) bool {
	tunMu.Lock()
	a := accesses[app]
	tunMu.Unlock()
	if a == nil {
		return false
	}
	tunMu.Lock()
	var failed []*link
	for _, l := range a.Links {
		if l.State == linkFailed {
			failed = append(failed, l)
		}
	}
	tunMu.Unlock()
	for _, l := range failed {
		a.retryNow(l, true)
	}
	safe.Go("access_persist", func() { watchTunnels(context.Background()) })
	a.publish()
	return true
}

// ---------- восстановление после перезапуска демона ----------

// RestoreAccesses поднимает сохранённые доступы заново (с тем же ключом) и обновляет их сообщения в боте.
// Вызывается один раз при старте демона.
func RestoreAccesses(env *core.Env) {
	list := loadSavedAccesses()
	if len(list) == 0 {
		return
	}
	os.Remove(accessStatePath)
	for _, sa := range list {
		if !sa.Tunnels || time.Now().After(sa.Expiry) {
			continue
		}
		px, err := webproxy.Start(sa.Target, sa.Key)
		if err != nil {
			log.Printf("восстановление доступа %s: %v", sa.App, err)
			notifyClosed(sa)
			continue
		}
		a := openTunnels(env, sa.App, sa.Title, px.Port, px, sa.Expiry)
		a.startDirect()
		tunMu.Lock()
		a.chat, a.msg, a.target, a.restored = sa.Chat, sa.Msg, sa.Target, true
		saveAccesses()
		tunMu.Unlock()
		safe.Go("access_persist", func() { a.followUpdates() })
		log.Printf("доступ %s: восстанавливаю после перезапуска демона (до %s)", sa.App, sa.Expiry.Format("15:04"))
	}
}

func notifyClosed(sa savedAccess) {
	botMu.Lock()
	ed := botEdit
	botMu.Unlock()
	if ed == nil || sa.Chat == 0 || sa.Msg <= 0 {
		return
	}
	ed(sa.Chat, sa.Msg, "⚠️ Бот перезапускался — доступ закрыт, откройте заново.",
		[][][2]string{{{"🔓 Открыть доступ", "c:remote_open"}}, {{"◀️ Назад", "m:🔓 Удалённый доступ"}}})
}

// hostOf — только имя хоста ссылки (без ключа ?k=…) для журнала.
func hostOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexAny(u, "/?"); i >= 0 {
		u = u[:i]
	}
	return u
}

var keyRe = regexp.MustCompile(`k=[0-9a-fA-F]+`)

// redactErr убирает ключ доступа из текста ошибки.
func redactErr(err error) string {
	if err == nil {
		return ""
	}
	return keyRe.ReplaceAllString(err.Error(), "k=***")
}

// closeAccessByButton — кнопка «⛔ Закрыть доступ»: останавливает все туннели приложения.
func closeAccessByButton(app string) bool {
	tunMu.Lock()
	defer tunMu.Unlock()
	if accesses[app] == nil {
		return false
	}
	log.Printf("доступ %s: закрыт кнопкой", app)
	dropApp(app)
	return true
}

// closeAccessFull закрывает доступ целиком: туннели и порт на WAN (кнопка «⛔ Закрыть доступ»).
func closeAccessFull(ctx context.Context, env *core.Env, app string) bool {
	s := remote.Load()
	k, had := s.Rules[:0], false
	for _, r := range s.Rules {
		if r.App != app {
			k = append(k, r)
		} else {
			had = true
		}
	}
	if had {
		s.Rules = k
		s.Save()
		if err := remote.FWApply(s, wanIf(ctx, env), log.Writer()); err != nil {
			log.Printf("remote fw: %v", err)
		}
	}
	return closeAccessByButton(app) || had
}

// notifyExpired — время доступа вышло: сообщаем в его сообщении.
func notifyExpired(a *access) {
	text := "⌛ Время доступа «" + a.Title + "» вышло — туннели закрыты. Откройте доступ заново, если он ещё нужен."
	btns := [][][2]string{{{"🔓 Открыть доступ", "c:remote_open"}}, {{"◀️ Назад", "m:🔓 Удалённый доступ"}}}
	chat := a.chat
	if a.screen != nil {
		chat, _ = a.screen.Ref()
	}
	postNotice(chat, "exp:access:"+a.App, accessRoute(a.App), "⌛ Время доступа «"+esc(a.Title)+"» вышло — туннели закрыты.")
	if a.screen != nil {
		a.screen.Update(text, btns)
		return
	}
	botMu.Lock()
	ed := botEdit
	botMu.Unlock()
	if ed != nil && a.chat != 0 && a.msg > 0 {
		ed(a.chat, a.msg, text, btns)
	}
}

func upCount(v []linkView) int {
	n := 0
	for _, l := range v {
		if l.State == linkUp {
			n++
		}
	}
	return n
}
