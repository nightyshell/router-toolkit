package monitor

import (
	"sort"
	"strings"
	"time"
)

// USBState — снимок для сторожа USB (собирается без записи и без внешних процессов).
type USBState struct {
	Mounts     map[string]bool // метка раздела USB → смонтирован только для чтения
	BrokenApps []string        // приложения, от которых остались ссылки на пропавший USB
	Busy       bool            // rtk сам сейчас меняет разделы (форматирование, отключение)
	IOErr      string          // последняя новая строка журнала ядра об ошибке USB-диска
	IOErrN     int
	Notes      []string // происшествия по постоянному снимку USB (извлечён, отформатирован вне rtk, …)
}

// IOErrCooldown — не чаще одного уведомления об ошибках ввода-вывода за это время.
const IOErrCooldown = 20 * time.Minute

type usbWatch struct {
	seeded  bool
	mounts  map[string]bool // ro
	gone    map[string]bool // пропавшие разделы, о которых сообщили
	broken  map[string]bool
	lastErr time.Time
}

func (m *Monitor) checkUSB() []Event {
	if m.P.USB == nil {
		return nil
	}
	st := m.P.USB()
	w := &m.usb
	now := m.O.Now()
	var ev []Event
	add := func(t string) { ev = append(ev, Event{KindStorage, t, ""}) }
	if w.mounts == nil {
		w.mounts, w.gone, w.broken = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	labels := func(mp map[string]bool) []string {
		var r []string
		for k := range mp {
			r = append(r, k)
		}
		sort.Strings(r)
		return r
	}
	noted := len(st.Notes) > 0
	for _, n := range st.Notes {
		add(n)
	}
	// пропали
	for _, l := range labels(w.mounts) {
		if _, ok := st.Mounts[l]; ok {
			continue
		}
		delete(w.mounts, l)
		if st.Busy || noted {
			continue // rtk сам отключил/форматирует, либо о происшествии уже сказано по снимку
		}
		w.gone[l] = true
		t := "⚠️ <b>USB-накопитель отключился</b>: раздел «" + esc(l) + "» пропал."
		if len(st.BrokenApps) > 0 {
			t += "\nБез файлов остались: " + esc(strings.Join(st.BrokenApps, ", ")) + "."
		}
		add(t)
	}
	// появились / сменили режим
	for _, l := range labels(st.Mounts) {
		ro := st.Mounts[l]
		prev, had := w.mounts[l]
		w.mounts[l] = ro
		switch {
		case ro && (!had || !prev) && !st.Busy:
			add("⚠️ <b>Раздел USB «" + esc(l) + "» перешёл в режим «только чтение»</b> — возможна ошибка файловой системы или износ флешки.")
			w.gone[l] = true
		case !ro && w.gone[l] && !noted:
			delete(w.gone, l)
			add("✅ USB-раздел «" + esc(l) + "» снова доступен.")
		}
	}
	// приложения без файлов (в т.ч. сразу после перезапуска rtk)
	cur := map[string]bool{}
	var newly []string
	for _, a := range st.BrokenApps {
		cur[a] = true
		if !w.broken[a] {
			newly = append(newly, a)
		}
	}
	w.broken = cur
	if len(newly) > 0 && !st.Busy && !noted {
		add("⚠️ <b>Файлы приложений на USB пропали</b>: " + esc(strings.Join(newly, ", ")) +
			".\nФлешка отключена, отформатирована или повреждена. В «Каталоге утилит» можно очистить хвосты или установить заново.")
	}
	// ошибки ввода-вывода
	if st.IOErrN > 0 && w.seeded && (w.lastErr.IsZero() || now.Sub(w.lastErr) >= IOErrCooldown) {
		w.lastErr = now
		add("💾 <b>Ошибки чтения/записи USB-накопителя</b> в журнале ядра — флешка может быть повреждена.\n<code>" + esc(truncate(st.IOErr, 160)) + "</code>")
	}
	if !w.seeded {
		// первый снимок: о самих разделах не сообщаем (обычная загрузка), только о «только чтение» и пропавших файлах
		var keep []Event
		for _, e := range ev {
			if strings.Contains(e.Text, "только чтение") || strings.Contains(e.Text, "Файлы приложений") {
				keep = append(keep, e)
			}
		}
		ev = keep
		w.seeded = true
	}
	return ev
}
