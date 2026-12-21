// Package rotnotify замечает смену адресов туннелей в уже открытой сессии (бесплатные туннели живут ~1 ч и
// переподключаются с новым адресом) и сводит смены в одно тихое уведомление.
//
// Правила:
//   - первый адрес провайдера в начале сессии (в пределах Grace от New) — не смена, уведомления нет;
//   - адрес провайдера, который уже был живым, сменился на другой непустой — смена;
//   - провайдер впервые поднялся после Grace — тоже смена (пользователь этого адреса ещё не видел);
//   - адрес пропал (туннель перезапускается) — не смена: запоминается последний опубликованный адрес,
//     и если туннель вернулся с ТЕМ ЖЕ адресом, уведомления нет;
//   - смены в пределах Window сводятся в одно уведомление; Fire вызывается один раз за пачку.
package rotnotify

import (
	"sync"
	"time"
)

// Tracker — следит за адресами одной сессии. Нулевое значение не готово — используйте New.
type Tracker struct {
	Window time.Duration // окно сведения смен
	Grace  time.Duration // стартовый период: первые адреса провайдеров не считаются сменой
	Fire   func()        // вызывается (в своей горутине) по окончании окна; текст берёт из свежего состояния

	mu      sync.Mutex
	start   time.Time
	seen    map[string]string // провайдер → последний опубликованный (живой) адрес
	timer   *time.Timer
	stopped bool
	now     func() time.Time
	after   func(time.Duration, func()) *time.Timer
}

// New — трекер сессии, начавшейся сейчас.
func New(window, grace time.Duration, fire func()) *Tracker {
	t := &Tracker{Window: window, Grace: grace, Fire: fire, seen: map[string]string{}, now: time.Now, after: time.AfterFunc}
	t.start = t.now()
	return t
}

// Observe — текущие живые адреса (провайдер → адрес; пустые и отсутствующие — «сейчас не живой»).
// Возвращает true, если среди них есть смена (уведомление запланировано или уже ждёт в окне).
func (t *Tracker) Observe(cur map[string]string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return false
	}
	inGrace := t.now().Sub(t.start) < t.Grace
	rotated := false
	for name, addr := range cur {
		if addr == "" {
			continue
		}
		prev, had := t.seen[name]
		switch {
		case !had && inGrace:
		case !had, prev != addr:
			rotated = true
		}
		t.seen[name] = addr
	}
	if rotated && t.timer == nil && t.Fire != nil {
		t.timer = t.after(t.Window, t.fire)
	}
	return rotated
}

func (t *Tracker) fire() {
	t.mu.Lock()
	t.timer = nil
	stopped := t.stopped
	f := t.Fire
	t.mu.Unlock()
	if !stopped && f != nil {
		f()
	}
}

// Stop — сессия закрыта: отложенное уведомление отменяется, дальнейшие Observe игнорируются.
func (t *Tracker) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.stopped = true
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
}
