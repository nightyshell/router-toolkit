package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewDeviceSeedsThenNotifies(t *testing.T) {
	dir := t.TempDir()
	hosts := []Host{{MAC: "AA:01", Name: "phone", IP: "192.168.1.5", Wifi: true}}
	m := New(Probes{Hosts: func(context.Context) ([]Host, error) { return hosts, nil }}, Options{KnownFile: filepath.Join(dir, "known")})
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatalf("первый запуск не должен слать уведомления: %v", ev)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "known"))
	if strings.TrimSpace(string(b)) != "aa:01" {
		t.Fatalf("%q", b)
	}
	hosts = append(hosts, Host{MAC: "bb:02", Name: "<tv>", IP: "192.168.1.6"})
	ev := m.Tick(context.Background())
	if len(ev) != 1 || ev[0].Kind != KindNew || !strings.Contains(ev[0].Text, "&lt;tv&gt;") || !strings.Contains(ev[0].Text, "по кабелю") {
		t.Fatalf("%v", ev)
	}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatalf("повторно: %v", ev)
	}
	// после перезапуска монитора известные MAC читаются из файла
	m2 := New(Probes{Hosts: func(context.Context) ([]Host, error) { return hosts, nil }}, Options{KnownFile: filepath.Join(dir, "known")})
	if ev := m2.Tick(context.Background()); len(ev) != 0 {
		t.Fatalf("после рестарта: %v", ev)
	}
}

func TestInternetDebounceAndRecovery(t *testing.T) {
	ok := true
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	m := New(Probes{Internet: func(context.Context) (bool, bool) { return ok, true }}, Options{Now: func() time.Time { return now }})
	tick := func() []Event { return m.Tick(context.Background()) }
	ok = false
	if ev := tick(); len(ev) != 0 {
		t.Fatal("одна неудача — не авария")
	}
	ev := tick()
	if len(ev) != 1 || !strings.Contains(ev[0].Text, "пропал") {
		t.Fatalf("%v", ev)
	}
	if ev := tick(); len(ev) != 0 {
		t.Fatal("повтор аварии")
	}
	now = now.Add(7 * time.Minute)
	ok = true
	ev = tick()
	if len(ev) != 1 || !strings.Contains(ev[0].Text, "вернулся") || !strings.Contains(ev[0].Text, "7 мин") {
		t.Fatalf("%v", ev)
	}
}

func TestResourcesAndStorage(t *testing.T) {
	mem, free := 50, 500
	ev := "I/O error sector 1"
	m := New(Probes{
		Mem:     func() (int, bool) { return mem, true },
		Disk:    func() (int, int, bool) { return free, 10000, true },
		Storage: func() []Problem { return []Problem{{"io", "Ошибки ввода-вывода", ev}} },
	}, Options{})
	tick := func() []Event { return m.Tick(context.Background()) }
	if len(tick()) != 0 { // первый проход засевает историю ядра
		t.Fatal("seed")
	}
	mem = 93
	if len(tick()) != 0 {
		t.Fatal("одного замера мало")
	}
	if e := tick(); len(e) != 1 || e[0].Kind != KindResources {
		t.Fatalf("%v", e)
	}
	if len(tick()) != 0 {
		t.Fatal("повтор памяти")
	}
	free = 100 // 1% и 100 МБ
	if e := tick(); len(e) != 1 || !strings.Contains(e[0].Text, "место") {
		t.Fatalf("%v", e)
	}
	ev = "I/O error sector 2"
	if e := tick(); len(e) != 1 || e[0].Kind != KindStorage || !strings.Contains(e[0].Text, "sector 2") {
		t.Fatalf("%v", e)
	}
	if len(tick()) != 0 {
		t.Fatal("повтор флешки")
	}
}

func TestDisabledKindSilent(t *testing.T) {
	m := New(Probes{Internet: func(context.Context) (bool, bool) { return false, true }}, Options{Enabled: func(k string) bool { return k != KindNet }})
	m.Tick(context.Background())
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatalf("%v", ev)
	}
}

func TestVersionUpdated(t *testing.T) {
	f := filepath.Join(t.TempDir(), "ver")
	if ev := New(Probes{}, Options{VersionFile: f, Version: "0.1.5"}).Tick(context.Background()); len(ev) != 0 {
		t.Fatal("первый запуск")
	}
	ev := New(Probes{}, Options{VersionFile: f, Version: "0.1.6-dev"}).Tick(context.Background())
	if len(ev) != 1 || ev[0].Kind != KindUpdated || !strings.Contains(ev[0].Text, "0.1.5 → 0.1.6-dev") {
		t.Fatalf("%v", ev)
	}
	if ev := New(Probes{}, Options{VersionFile: f, Version: "0.1.6-dev"}).Tick(context.Background()); len(ev) != 0 {
		t.Fatal("повтор")
	}
}

func TestInQuiet(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		spec string
		t    time.Time
		want bool
	}{
		{"23:00-07:00", at(23, 30), true}, {"23:00-07:00", at(3, 0), true}, {"23:00-07:00", at(7, 0), false},
		{"23:00-07:00", at(12, 0), false}, {"00:00-08:00", at(1, 0), true}, {"", at(1, 0), false}, {"bad", at(1, 0), false},
	} {
		if InQuiet(c.spec, c.t) != c.want {
			t.Errorf("%s %v", c.spec, c.t)
		}
	}
}

func TestRunRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ok atomic.Bool
	var calls atomic.Int32
	m := New(Probes{Internet: func(context.Context) (bool, bool) { return false, true }}, Options{MinInterval: time.Millisecond})
	done := make(chan struct{})
	go func() {
		m.Run(ctx, 5*time.Millisecond, func(_ context.Context, text string) error {
			calls.Add(1)
			if !ok.Load() {
				return errors.New("нет сети")
			}
			cancel()
			return nil
		})
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	ok.Store(true)
	<-done
	if calls.Load() < 2 {
		t.Fatalf("повторов не было: %d", calls.Load())
	}
}

func TestReleaseNotifiedOnce(t *testing.T) {
	dir := t.TempDir()
	tag := "v0.1.17-dev"
	m := New(Probes{
		Release: func(context.Context) (string, string, bool) { return tag, "**Новое**", true },
		Newer:   func(cur, t string) bool { return cur != t },
	}, Options{Version: "v0.1.16-dev", ReleaseFile: dir + "/rel", VersionFile: dir + "/ver"})
	ev := m.Tick(context.Background())
	var got []Event
	for _, e := range ev {
		if e.Kind == KindRelease {
			got = append(got, e)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0].Text, "v0.1.17-dev") || !strings.Contains(got[0].Text, "Обновить rtk") {
		t.Fatalf("%v", ev)
	}
	for _, e := range m.Tick(context.Background()) {
		if e.Kind == KindRelease {
			t.Fatal("повторное уведомление о той же версии")
		}
	}
	// новая версия — новое уведомление; равная текущей — нет
	tag = "v0.1.18-dev"
	n := 0
	for _, e := range m.Tick(context.Background()) {
		if e.Kind == KindRelease {
			n++
		}
	}
	if n != 1 {
		t.Fatal("нет уведомления о следующей версии")
	}
	m2 := New(Probes{Release: func(context.Context) (string, string, bool) { return "v0.1.16-dev", "", true }, Newer: func(c, t string) bool { return c != t }},
		Options{Version: "v0.1.16-dev", ReleaseFile: dir + "/rel2"})
	for _, e := range m2.Tick(context.Background()) {
		if e.Kind == KindRelease {
			t.Fatal("уведомление о текущей версии")
		}
	}
}

func TestNewDeviceCarriesInfoAndMAC(t *testing.T) {
	dir := t.TempDir()
	hosts := []Host{{MAC: "02:00:00:00:00:11"}}
	m := New(Probes{Hosts: func(context.Context) ([]Host, error) { return hosts, nil }}, Options{KnownFile: filepath.Join(dir, "known")})
	m.Tick(context.Background())
	hosts = append(hosts, Host{MAC: "02:00:00:00:00:12", Name: "x", Info: "🆕 <b>Новое устройство</b>\nподробности"})
	ev := m.Tick(context.Background())
	if len(ev) != 1 || ev[0].MAC != "02:00:00:00:00:12" || !strings.Contains(ev[0].Text, "подробности") {
		t.Fatalf("%+v", ev)
	}
}

func TestRunEventsPassesMAC(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	hosts := []Host{{MAC: "02:00:00:00:00:11"}}
	m := New(Probes{Hosts: func(context.Context) ([]Host, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]Host(nil), hosts...), nil
	}}, Options{KnownFile: filepath.Join(dir, "known"), MinInterval: time.Millisecond, Now: time.Now})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Event, 4)
	go m.RunEvents(ctx, time.Millisecond, func(_ context.Context, e Event) error { got <- e; return nil })
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	hosts = append(hosts, Host{MAC: "02:00:00:00:00:12", Name: "n"})
	mu.Unlock()
	select {
	case e := <-got:
		if e.MAC != "02:00:00:00:00:12" || e.Kind != KindNew {
			t.Fatalf("%+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("событие не пришло")
	}
}
