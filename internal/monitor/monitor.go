// Package monitor — лёгкий фоновый наблюдатель за роутером: раз в минуту (настраивается) проверяет
// несколько дешёвых источников и формирует уведомления для бота. Постоянно в памяти хранится только
// несколько флагов; список известных MAC-адресов живёт в файле.
package monitor

import (
	"bufio"
	"context"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Виды уведомлений (ключи notify.<kind> в конфигурации).
const (
	KindNew       = "new"       // новое устройство
	KindNet       = "net"       // интернет пропал / вернулся
	KindStorage   = "storage"   // ошибки флешки в журнале ядра
	KindResources = "resources" // мало памяти или места
	KindUpdated   = "updated"   // rtk обновился
	KindRelease   = "release"   // вышла новая версия rtk
)

// Host — устройство из списка клиентов.
type Host struct {
	MAC, Name, IP string
	Wifi          bool
	Info          string // готовый HTML-текст уведомления «Новое устройство» (если пусто — короткий текст по умолчанию)
}

// Problem — запись о проблеме (например с флешкой); Evidence меняется, когда появляются новые ошибки.
type Problem struct{ Key, Text, Evidence string }

// Probes — источники данных; любой может быть nil.
type Probes struct {
	Hosts    func(ctx context.Context) ([]Host, error)
	Internet func(ctx context.Context) (ok, known bool)
	Disk     func() (freeMB, totalMB int, ok bool)
	Mem      func() (usedPct int, ok bool)
	Storage  func() []Problem
	USB      func() USBState // сторож USB: пропажа раздела, «только чтение», ошибки, пропавшие файлы
	// Release — новейшая версия rtk и описание (ok=false — проверить не удалось). Опрашивать можно часто:
	// реальная проверка редкая, это зависит от функции.
	Release func(ctx context.Context) (tag, notes string, ok bool)
	// Newer — тег новее текущей версии (по умолчанию «не равна»).
	Newer func(cur, tag string) bool
}

// Options — настройки и файлы состояния.
type Options struct {
	Enabled     func(kind string) bool
	Quiet       func() string // "23:00-07:00" или ""
	KnownFile   string        // известные MAC, по одному в строке
	VersionFile string        // последняя запущенная версия rtk
	ReleaseFile string        // версия, о которой уже сообщали («вышла новая»)
	Version     string
	Now         func() time.Time
	MaxKnown    int
	MinInterval time.Duration // нижняя граница периода опроса (по умолчанию 15 с)
}

// Event — уведомление (HTML).
// MAC заполнен у «нового устройства»: к уведомлению добавляются кнопки управления клиентом.
type Event struct{ Kind, Text, MAC string }

type Monitor struct {
	P Probes
	O Options

	known       map[string]bool
	seeded      bool
	netFails    int
	netDown     bool
	netSince    time.Time
	memHigh     int
	memAlarm    bool
	diskAlarm   bool
	stSeen      map[string]string
	stSeeded    bool
	versionDone bool
	usb         usbWatch
}

func New(p Probes, o Options) *Monitor {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MinInterval == 0 {
		o.MinInterval = 15 * time.Second
	}
	if o.MaxKnown == 0 {
		o.MaxKnown = 2000
	}
	if o.Enabled == nil {
		o.Enabled = func(string) bool { return true }
	}
	return &Monitor{P: p, O: o, stSeen: map[string]string{}}
}

func (m *Monitor) on(kind string) bool { return m.O.Enabled(kind) }

func esc(s string) string { return html.EscapeString(s) }

// InQuiet сообщает, попадает ли момент t в тихие часы spec («23:00-07:00», допускается переход через полночь).
func InQuiet(spec string, t time.Time) bool {
	a, b, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return false
	}
	pa, e1 := time.Parse("15:04", strings.TrimSpace(a))
	pb, e2 := time.Parse("15:04", strings.TrimSpace(b))
	if e1 != nil || e2 != nil {
		return false
	}
	cur := t.Hour()*60 + t.Minute()
	from, to := pa.Hour()*60+pa.Minute(), pb.Hour()*60+pb.Minute()
	if from == to {
		return false
	}
	if from < to {
		return cur >= from && cur < to
	}
	return cur >= from || cur < to
}

// Tick выполняет одну проверку и возвращает новые события. Состояние обновляется всегда,
// даже если вид уведомления выключен (чтобы при включении не пришла «старая» новость).
func (m *Monitor) Tick(ctx context.Context) []Event {
	var ev []Event
	ev = append(ev, m.checkVersion()...)
	ev = append(ev, m.checkRelease(ctx)...)
	ev = append(ev, m.checkHosts(ctx)...)
	ev = append(ev, m.checkNet(ctx)...)
	ev = append(ev, m.checkResources()...)
	ev = append(ev, m.checkStorage()...)
	ev = append(ev, m.checkUSB()...)
	var out []Event
	for _, e := range ev {
		if m.on(e.Kind) {
			out = append(out, e)
		}
	}
	return out
}

func (m *Monitor) checkVersion() []Event {
	if m.versionDone || m.O.VersionFile == "" || m.O.Version == "" {
		return nil
	}
	m.versionDone = true
	prev := ""
	if b, err := os.ReadFile(m.O.VersionFile); err == nil {
		prev = strings.TrimSpace(string(b))
	}
	if prev == m.O.Version {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(m.O.VersionFile), 0o755)
	_ = os.WriteFile(m.O.VersionFile, []byte(m.O.Version+"\n"), 0o644)
	if prev == "" {
		return nil
	}
	return []Event{{KindUpdated, fmt.Sprintf("✅ <b>rtk обновлён</b>\n%s → %s", esc(prev), esc(m.O.Version)), ""}}
}

// checkRelease сообщает о новой версии rtk один раз на версию (запоминает её в файле, даже если вид выключен).
func (m *Monitor) checkRelease(ctx context.Context) []Event {
	if m.P.Release == nil || m.O.ReleaseFile == "" || m.O.Version == "" {
		return nil
	}
	tag, notes, ok := m.P.Release(ctx)
	if !ok || tag == "" {
		return nil
	}
	newer := m.P.Newer
	if newer == nil {
		newer = func(cur, t string) bool { return cur != t }
	}
	if !newer(m.O.Version, tag) {
		return nil
	}
	if b, err := os.ReadFile(m.O.ReleaseFile); err == nil && strings.TrimSpace(string(b)) == tag {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(m.O.ReleaseFile), 0o755)
	_ = os.WriteFile(m.O.ReleaseFile, []byte(tag+"\n"), 0o644)
	t := fmt.Sprintf("🆕 <b>Вышла новая версия rtk</b>\n%s (у вас %s)", esc(tag), esc(m.O.Version))
	if n := strings.TrimSpace(notes); n != "" {
		r := []rune(n)
		if len(r) > 300 {
			n = string(r[:300]) + "…"
		}
		t += "\n\n" + esc(n)
	}
	t += "\n\nОбновить: 🧩 Entware и rtk → 🔄 Обновить rtk."
	return []Event{{KindRelease, t, ""}}
}

func (m *Monitor) loadKnown() {
	m.known = map[string]bool{}
	if m.O.KnownFile == "" {
		return
	}
	f, err := os.Open(m.O.KnownFile)
	if err != nil {
		return
	}
	defer f.Close()
	m.seeded = true
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if mac := strings.ToLower(strings.TrimSpace(sc.Text())); mac != "" {
			m.known[mac] = true
		}
	}
}

func (m *Monitor) saveKnown() {
	if m.O.KnownFile == "" {
		return
	}
	macs := make([]string, 0, len(m.known))
	for k := range m.known {
		macs = append(macs, k)
	}
	sort.Strings(macs)
	if len(macs) > m.O.MaxKnown {
		macs = macs[len(macs)-m.O.MaxKnown:]
	}
	_ = os.MkdirAll(filepath.Dir(m.O.KnownFile), 0o755)
	tmp := m.O.KnownFile + ".tmp"
	if os.WriteFile(tmp, []byte(strings.Join(macs, "\n")+"\n"), 0o644) == nil {
		_ = os.Rename(tmp, m.O.KnownFile)
	}
}

func (m *Monitor) checkHosts(ctx context.Context) []Event {
	if m.P.Hosts == nil {
		return nil
	}
	hosts, err := m.P.Hosts(ctx)
	if err != nil {
		return nil
	}
	if m.known == nil {
		m.loadKnown()
	}
	first := !m.seeded // файла ещё нет: запоминаем всех, не спамим
	var ev []Event
	changed := false
	for _, h := range hosts {
		mac := strings.ToLower(h.MAC)
		if mac == "" || m.known[mac] {
			continue
		}
		m.known[mac] = true
		changed = true
		if first {
			continue
		}
		how := "по кабелю"
		if h.Wifi {
			how = "по Wi-Fi"
		}
		name := h.Name
		if name == "" {
			name = "без имени"
		}
		text := h.Info
		if text == "" {
			text = fmt.Sprintf("🆕 <b>Новое устройство</b> %s\nИмя: %s\nIP: <code>%s</code>\nMAC: <code>%s</code>", how, esc(name), esc(h.IP), esc(mac))
		}
		ev = append(ev, Event{KindNew, text, mac})
	}
	if changed || first {
		m.saveKnown()
		m.seeded = true
	}
	return ev
}

func (m *Monitor) checkNet(ctx context.Context) []Event {
	if m.P.Internet == nil {
		return nil
	}
	ok, known := m.P.Internet(ctx)
	if !known {
		return nil
	}
	now := m.O.Now()
	if ok {
		m.netFails = 0
		if m.netDown {
			m.netDown = false
			d := now.Sub(m.netSince).Round(time.Minute)
			return []Event{{KindNet, fmt.Sprintf("✅ <b>Интернет вернулся</b>\nНе было около %s.", durText(d)), ""}}
		}
		return nil
	}
	m.netFails++
	if m.netFails == 2 && !m.netDown { // два проверки подряд — не мигание
		m.netDown = true
		m.netSince = now
		return []Event{{KindNet, "❌ <b>Интернет пропал</b>\nКак только связь вернётся, я напишу.", ""}}
	}
	return nil
}

func durText(d time.Duration) string {
	if d < time.Minute {
		return "минуты"
	}
	h, mi := int(d.Hours()), int(d.Minutes())%60
	if h > 0 {
		return fmt.Sprintf("%d ч %d мин", h, mi)
	}
	return fmt.Sprintf("%d мин", mi)
}

func (m *Monitor) checkResources() []Event {
	var ev []Event
	if m.P.Mem != nil {
		if pct, ok := m.P.Mem(); ok {
			switch {
			case pct >= 90:
				m.memHigh++
				if m.memHigh >= 2 && !m.memAlarm {
					m.memAlarm = true
					ev = append(ev, Event{KindResources, fmt.Sprintf("🧠 <b>Мало памяти</b>: занято %d%%. Роутер может начать тормозить или перезапускать службы.", pct), ""})
				}
			case pct < 80:
				m.memHigh, m.memAlarm = 0, false
			}
		}
	}
	if m.P.Disk != nil {
		if free, total, ok := m.P.Disk(); ok && total > 0 {
			pct := free * 100 / total
			switch {
			case (pct < 5 || free < 20) && !m.diskAlarm:
				m.diskAlarm = true
				ev = append(ev, Event{KindResources, fmt.Sprintf("💾 <b>Заканчивается место</b> на флешке: свободно %d МБ (%d%%).", free, pct), ""})
			case pct > 10 && free > 50:
				m.diskAlarm = false
			}
		}
	}
	return ev
}

func (m *Monitor) checkStorage() []Event {
	if m.P.Storage == nil {
		return nil
	}
	var ev []Event
	for _, p := range m.P.Storage() {
		prev, seen := m.stSeen[p.Key]
		m.stSeen[p.Key] = p.Evidence
		if !m.stSeeded || (seen && prev == p.Evidence) {
			continue
		}
		t := "💾 <b>Проблема с флешкой</b>\n" + esc(p.Text)
		if p.Evidence != "" {
			t += "\n<code>" + esc(truncate(p.Evidence, 160)) + "</code>"
		}
		ev = append(ev, Event{KindStorage, t, ""})
	}
	m.stSeeded = true
	return ev
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

type pending struct {
	kind, text, mac string
	at              time.Time
}

// Run проверяет раз в interval и отправляет события через send. Если отправка не удалась
// (например, пропал интернет и Telegram недоступен), сообщение хранится и повторяется до 2 часов.
// В тихие часы события не отправляются (и не копятся).
func (m *Monitor) Run(ctx context.Context, interval time.Duration, send func(ctx context.Context, text string) error) {
	m.RunEvents(ctx, interval, func(ctx context.Context, e Event) error { return send(ctx, e.Text) })
}

// RunEvents — как Run, но отправляет событие целиком (нужен MAC нового устройства для кнопок).
func (m *Monitor) RunEvents(ctx context.Context, interval time.Duration, send func(ctx context.Context, e Event) error) {
	if interval < m.O.MinInterval {
		interval = m.O.MinInterval
	}
	var queue []pending
	flush := func() {
		var rest []pending
		for _, p := range queue {
			if m.O.Now().Sub(p.at) > 2*time.Hour {
				continue
			}
			if err := send(ctx, Event{Kind: p.kind, Text: p.text, MAC: p.mac}); err != nil {
				rest = append(rest, p)
			}
		}
		queue = rest
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		var evs []Event
		safe.Run("монитор уведомлений", func() { evs = m.Tick(ctx) })
		for _, e := range evs {
			if m.O.Quiet != nil && InQuiet(m.O.Quiet(), m.O.Now()) {
				continue
			}
			queue = append(queue, pending{e.Kind, e.Text, e.MAC, m.O.Now()})
		}
		if len(queue) > 20 {
			queue = queue[len(queue)-20:]
		}
		safe.Run("монитор: отправка", flush)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
