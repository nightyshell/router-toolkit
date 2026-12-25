// Package usbsnap — постоянный снимок состояния USB и утилит на USB (/opt/var/lib/rtk/usb-state.json)
// и разбор происшествий: флешку извлекли, отформатировали вне rtk, подключили другую, утилита пропала.
// Снимок собирается без внешних процессов (/proc/mounts, /tmp/mnt, /sys/block) и пишется на флеш
// только когда состояние действительно изменилось.
package usbsnap

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Disk — USB-диск.
type Disk struct {
	Dev    string `json:"dev"`
	Model  string `json:"model,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	Serial string `json:"serial,omitempty"`
	Size   uint64 `json:"size"`
}

// Part — смонтированный раздел USB.
type Part struct {
	Dev   string `json:"dev"`
	UUID  string `json:"uuid,omitempty"`
	Label string `json:"label,omitempty"`
	FS    string `json:"fs,omitempty"`
	Mount string `json:"mount"`
	RO    bool   `json:"ro,omitempty"`
}

// Name — как называть раздел пользователю.
func (p Part) Name() string {
	if p.Label != "" {
		return p.Label
	}
	if p.UUID != "" {
		return p.UUID
	}
	return p.Dev
}

// key — устойчивый признак раздела.
func (p Part) key() string {
	if p.UUID != "" {
		return "u:" + p.UUID
	}
	return "d:" + p.Dev + ":" + p.Label
}

// App — утилита, чьи файлы лежат на USB.
type App struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Mount string `json:"mount,omitempty"`
	UUID  string `json:"uuid,omitempty"`
	Kind  string `json:"kind"`
}

// State — содержимое файла состояния.
type State struct {
	Disks     []Disk `json:"disks"`
	Parts     []Part `json:"parts"`
	Apps      []App  `json:"apps"`
	Unplugged bool   `json:"unplugged,omitempty"` // накопитель из сохранённого состояния сейчас извлечён
	UpdatedAt int64  `json:"updated_at"`
}

// Live — текущее состояние плюс признаки поломки.
type Live struct {
	State
	Broken []App // утилиты, от которых остались только ссылки на пропавший USB
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// usbSerial ищет серийный номер USB-устройства, поднимаясь от SCSI-устройства к его USB-родителю.
func usbSerial(dev string) string {
	p, err := filepath.EvalSymlinks(filepath.Join("/sys/block", dev, "device"))
	if err != nil {
		return ""
	}
	for i := 0; i < 8 && len(p) > len("/sys"); i++ {
		if _, err := os.Stat(filepath.Join(p, "idVendor")); err == nil {
			return readTrim(filepath.Join(p, "serial"))
		}
		p = filepath.Dir(p)
	}
	return ""
}

// Disks — подключённые USB-диски (/sys/block/sd*).
func Disks() []Disk {
	ents, _ := filepath.Glob("/sys/block/sd*")
	var out []Disk
	for _, d := range ents {
		name := filepath.Base(d)
		var sz uint64
		for _, c := range readTrim(filepath.Join(d, "size")) {
			if c < '0' || c > '9' {
				break
			}
			sz = sz*10 + uint64(c-'0')
		}
		out = append(out, Disk{Dev: name, Model: readTrim(filepath.Join(d, "device/model")),
			Vendor: readTrim(filepath.Join(d, "device/vendor")), Serial: usbSerial(name), Size: sz * 512})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dev < out[j].Dev })
	return out
}

// Parts — смонтированные разделы USB (/dev/sd* под /tmp/mnt). На KeeneticOS каталог точки монтирования
// назван по UUID, а метка — симлинк на него в /tmp/mnt.
func Parts(mounts, mntDir string) []Part {
	data, err := os.ReadFile(mounts)
	if err != nil {
		return nil
	}
	labels := map[string]string{} // uuid → метка
	if ents, err := os.ReadDir(mntDir); err == nil {
		for _, e := range ents {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			if t, err := os.Readlink(filepath.Join(mntDir, e.Name())); err == nil {
				labels[filepath.Base(t)] = e.Name()
			}
		}
	}
	var out []Part
	for _, line := range bytes.Split(data, []byte("\n")) {
		f := strings.Fields(string(line))
		if len(f) < 4 || !strings.HasPrefix(f[0], "/dev/sd") || !strings.HasPrefix(f[1], mntDir+"/") {
			continue
		}
		base := strings.TrimPrefix(f[1], mntDir+"/")
		if strings.Contains(base, "/") {
			continue
		}
		p := Part{Dev: strings.TrimPrefix(f[0], "/dev/"), FS: f[2], Mount: f[1]}
		if l, ok := labels[base]; ok {
			p.UUID, p.Label = base, l
		} else {
			p.Label = base // смонтирован по метке
		}
		for _, o := range strings.Split(f[3], ",") {
			if o == "ro" {
				p.RO = true
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dev < out[j].Dev })
	return out
}

// Load читает сохранённое состояние (ok=false — файла нет или он испорчен).
func Load(path string) (State, bool) {
	var s State
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &s) != nil {
		return State{}, false
	}
	return s, true
}

func norm(s State) []byte {
	s.UpdatedAt = 0
	b, _ := json.Marshal(s)
	return b
}

// Save пишет состояние атомарно, только если оно изменилось (без учёта UpdatedAt). Возвращает, была ли запись.
func Save(path string, s State) (bool, error) {
	if old, ok := Load(path); ok && bytes.Equal(norm(old), norm(s)) {
		return false, nil
	}
	s.UpdatedAt = time.Now().Unix()
	b, err := json.Marshal(&s)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// sameDisk — тот же накопитель: по серийному номеру, иначе по модели и близкому размеру (±10 %).
func sameDisk(a, b Disk) bool {
	if a.Serial != "" && b.Serial != "" {
		return a.Serial == b.Serial
	}
	if a.Model != b.Model || a.Vendor != b.Vendor {
		return false
	}
	if a.Size == 0 || b.Size == 0 {
		return true
	}
	d := float64(a.Size) - float64(b.Size)
	if d < 0 {
		d = -d
	}
	return d/float64(a.Size) <= 0.10
}

func sameDisks(a, b []Disk) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		found := false
		for _, y := range b {
			if sameDisk(x, y) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func partKeys(ps []Part) map[string]bool {
	m := map[string]bool{}
	for _, p := range ps {
		m[p.key()] = true
	}
	return m
}

func names(ps []Part) string {
	var r []string
	for _, p := range ps {
		r = append(r, "«"+p.Name()+"»")
	}
	return strings.Join(r, ", ")
}

func appNames(as []App) string {
	var r []string
	for _, a := range as {
		r = append(r, a.Name)
	}
	return strings.Join(r, ", ")
}

func diskNames(ds []Disk) string {
	var r []string
	for _, d := range ds {
		n := strings.TrimSpace(d.Vendor + " " + d.Model)
		if n == "" {
			n = d.Dev
		}
		r = append(r, n)
	}
	return strings.Join(r, ", ")
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Tracker сравнивает сохранённое состояние с текущим.
type Tracker struct {
	mu      sync.Mutex
	Path    string
	saved   State
	have    bool
	loaded  bool
	wasBusy bool
	lost    map[string]bool // утилиты, о пропаже которых уже сообщили
}

// New — трекер с файлом состояния path.
func New(path string) *Tracker { return &Tracker{Path: path, lost: map[string]bool{}} }

// Step — одна проверка. live — текущее состояние, busy — rtk сам меняет разделы или приложения.
// Возвращает HTML-уведомления (без дублей с проверками «только чтение» и ошибок ядра).
func (t *Tracker) Step(live Live, busy bool) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.loaded {
		t.saved, t.have = Load(t.Path)
		t.loaded = true
	}
	var ev []string
	add := func(s string) { ev = append(ev, s) }
	cur := live.State

	if !t.have { // первый запуск: молча запоминаем
		t.saved, t.have = cur, true
		_, _ = Save(t.Path, t.saved)
		return nil
	}
	if busy {
		t.wasBusy = true
		return nil
	}
	if t.wasBusy { // rtk сам менял разделы/утилиты — новое состояние считаем намеренным
		t.wasBusy = false
		t.saved = cur
		t.saved.Unplugged = false
		_, _ = Save(t.Path, t.saved)
		return nil
	}

	s := t.saved
	switch {
	case len(cur.Disks) == 0 && len(s.Disks) > 0 && !s.Unplugged:
		// A. извлечён (в т.ч. пока роутер был выключен)
		msg := "⚠️ <b>USB-накопитель извлечён</b>"
		if n := diskNames(s.Disks); n != "" {
			msg += ": " + esc(n)
		}
		if p := names(s.Parts); p != "" {
			msg += " (разделы " + esc(p) + ")"
		}
		msg += "."
		if len(s.Apps) > 0 {
			msg += "\nУтилиты на USB временно недоступны: " + esc(appNames(s.Apps)) +
				" — заработают, когда вернёте флешку, либо можно очистить хвосты в «Приложениях»."
		}
		add(msg)
		t.saved.Unplugged = true
	case len(cur.Disks) == 0:
		// по-прежнему без USB
	case s.Unplugged && sameDisks(s.Disks, cur.Disks):
		// F. прежний накопитель вернулся
		if len(cur.Parts) > 0 {
			msg := "✅ <b>Прежний USB-накопитель снова подключён</b>"
			if p := names(cur.Parts); p != "" {
				msg += ": " + esc(p)
			}
			msg += "."
			if len(s.Apps) > 0 {
				msg += "\nУтилиты на USB: " + esc(appNames(s.Apps)) + "."
			}
			add(msg)
			t.saved = cur
		}
	case !sameDisks(s.Disks, cur.Disks):
		// C. другой накопитель
		msg := "ℹ️ <b>Подключён другой USB-накопитель</b>: " + esc(diskNames(s.Disks)) + " → " + esc(diskNames(cur.Disks)) + "."
		if len(s.Apps) > 0 {
			msg += "\nПрежние утилиты (" + esc(appNames(s.Apps)) + ") остались на старой флешке."
		}
		add(msg)
		t.saved = cur
	default:
		// тот же накопитель
		oldK, newK := partKeys(s.Parts), partKeys(cur.Parts)
		kept, gone, added := 0, 0, 0
		for k := range oldK {
			if newK[k] {
				kept++
			} else {
				gone++
			}
		}
		for k := range newK {
			if !oldK[k] {
				added++
			}
		}
		switch {
		case added > 0 && len(s.Parts) > 0:
			// B. появились разделы с новыми UUID — отформатирован/переразмечен вне rtk
			msg := "⚠️ <b>USB-накопитель отформатирован или переразмечен вне rtk</b>: " + esc(names(s.Parts)) + " → " + esc(names(cur.Parts)) + "."
			if len(s.Apps) > 0 {
				msg += "\nФайлы прежних утилит (" + esc(appNames(s.Apps)) + ") стёрты — в «Приложениях» можно очистить хвосты или установить их заново."
			}
			add(msg)
			t.saved = cur
		case gone > 0 && kept == 0 && len(cur.Parts) == 0 && !s.Unplugged:
			// диск на месте, но ни один раздел не смонтирован
			msg := "⚠️ <b>Разделы USB не смонтированы</b>: " + esc(names(s.Parts)) + " — накопитель подключён, но разделы недоступны."
			if len(s.Apps) > 0 {
				msg += "\nУтилиты на USB временно недоступны: " + esc(appNames(s.Apps)) + "."
			}
			add(msg)
			t.saved.Unplugged = true
		default:
			// D. пропажа отдельного раздела — сообщает прежний сторож («раздел пропал»)
			if s.Unplugged && kept > 0 {
				add("✅ <b>Разделы USB снова смонтированы</b>: " + esc(names(cur.Parts)) + ".")
				t.saved.Unplugged = false
			}
			// E. утилита пропала, хотя её раздел смонтирован с тем же UUID
			curApps := map[string]bool{}
			for _, a := range cur.Apps {
				curApps[a.ID] = true
			}
			broken := map[string]bool{}
			for _, a := range live.Broken {
				broken[a.ID] = true
			}
			var keep []App
			for _, a := range s.Apps {
				if curApps[a.ID] && !broken[a.ID] {
					keep = append(keep, a)
					delete(t.lost, a.ID)
					continue
				}
				mounted := a.UUID == "" || newK["u:"+a.UUID]
				if !mounted {
					keep = append(keep, a) // раздел сейчас недоступен — это извлечено/не смонтировано
					continue
				}
				if !t.lost[a.ID] {
					add("⚠️ <b>Приложение " + esc(a.Name) + " на USB пропало или повреждено нештатно</b> — его раздел смонтирован, а файлов нет. В «Приложениях» можно очистить хвосты или установить заново.")
					t.lost[a.ID] = true
				}
			}
			known := map[string]bool{}
			for _, a := range keep {
				known[a.ID] = true
			}
			for _, a := range cur.Apps {
				if !known[a.ID] {
					keep = append(keep, a)
				}
			}
			sort.Slice(keep, func(i, j int) bool { return keep[i].ID < keep[j].ID })
			t.saved.Apps = keep
			if !s.Unplugged || kept > 0 {
				// разделы, пропавшие по одному, остаются в ожидании — их вернёт прежний сторож
				if gone == 0 {
					t.saved.Parts = cur.Parts
				}
			}
			t.saved.Disks = cur.Disks
		}
	}
	_, _ = Save(t.Path, t.saved)
	return ev
}
