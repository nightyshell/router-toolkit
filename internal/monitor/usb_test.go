package monitor

import (
	"context"
	"strings"
	"testing"
	"time"
)

func usbMon(st *USBState, now *time.Time) *Monitor {
	return New(Probes{USB: func() USBState { return *st }}, Options{Now: func() time.Time { return *now }})
}

func texts(ev []Event) string {
	var r []string
	for _, e := range ev {
		r = append(r, e.Text)
	}
	return strings.Join(r, " | ")
}

func TestUSBVanishRecover(t *testing.T) {
	now := time.Now()
	st := USBState{Mounts: map[string]bool{"APPS": false}}
	m := usbMon(&st, &now)
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("загрузка — тихо:", texts(ev))
	}
	st = USBState{Mounts: map[string]bool{}, BrokenApps: []string{"z2k"}}
	j := texts(m.Tick(context.Background()))
	if !strings.Contains(j, "отключился") || !strings.Contains(j, "APPS") || !strings.Contains(j, "z2k") {
		t.Fatal(j)
	}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("повтор:", texts(ev))
	}
	st = USBState{Mounts: map[string]bool{"APPS": false}}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "снова доступен") {
		t.Fatal(j)
	}
}

func TestUSBReadOnly(t *testing.T) {
	now := time.Now()
	st := USBState{Mounts: map[string]bool{"APPS": false}}
	m := usbMon(&st, &now)
	m.Tick(context.Background())
	st.Mounts = map[string]bool{"APPS": true}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "только чтение") {
		t.Fatal(j)
	}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("повтор")
	}
	st.Mounts = map[string]bool{"APPS": false}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "снова доступен") {
		t.Fatal(j)
	}
}

func TestUSBSuppressedDuringOwnOps(t *testing.T) {
	now := time.Now()
	st := USBState{Mounts: map[string]bool{"APPS": false}}
	m := usbMon(&st, &now)
	m.Tick(context.Background())
	st = USBState{Mounts: map[string]bool{}, Busy: true}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("форматирование из бота — не авария:", texts(ev))
	}
	st = USBState{Mounts: map[string]bool{"APPS": false}}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("после своей операции «восстановлено» не нужно:", texts(ev))
	}
}

func TestUSBIOErrCooldown(t *testing.T) {
	now := time.Now()
	st := USBState{}
	m := usbMon(&st, &now)
	m.Tick(context.Background())
	st = USBState{IOErr: "I/O error, dev sda", IOErrN: 3}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "Ошибки чтения/записи") {
		t.Fatal(j)
	}
	now = now.Add(5 * time.Minute)
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("в пределах паузы — молчим")
	}
	now = now.Add(IOErrCooldown)
	if ev := m.Tick(context.Background()); len(ev) != 1 {
		t.Fatal("после паузы — снова")
	}
}

func TestUSBBrokenAppsOnStartAndTransition(t *testing.T) {
	now := time.Now()
	st := USBState{BrokenApps: []string{"z2k"}}
	m := usbMon(&st, &now)
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "Файлы приложений") {
		t.Fatal("после перезапуска rtk — сообщить о пропавших файлах:", j)
	}
	if ev := m.Tick(context.Background()); len(ev) != 0 {
		t.Fatal("повтор")
	}
	st.BrokenApps = []string{"z2k", "nfqws2"}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "nfqws2") || strings.Contains(j, "z2k,") {
		t.Fatal(j)
	}
}

func TestUSBNoUSBNoNoise(t *testing.T) {
	now := time.Now()
	st := USBState{}
	m := usbMon(&st, &now)
	for i := 0; i < 3; i++ {
		if ev := m.Tick(context.Background()); len(ev) != 0 {
			t.Fatal(texts(ev))
		}
	}
}

func TestUSBNotesReplaceOldVanishAlert(t *testing.T) {
	now := time.Now()
	st := USBState{Mounts: map[string]bool{"APPS": false}}
	m := usbMon(&st, &now)
	m.Tick(context.Background())
	st = USBState{Mounts: map[string]bool{}, BrokenApps: []string{"z2k"}, Notes: []string{"⚠️ <b>USB-накопитель извлечён</b>: Stick"}}
	j := texts(m.Tick(context.Background()))
	if !strings.Contains(j, "извлечён") || strings.Contains(j, "отключился") || strings.Contains(j, "Файлы приложений") {
		t.Fatal("дубль уведомлений:", j)
	}
	st = USBState{Mounts: map[string]bool{"APPS": false}, Notes: []string{"✅ <b>Прежний USB-накопитель снова подключён</b>"}}
	j = texts(m.Tick(context.Background()))
	if !strings.Contains(j, "снова подключён") || strings.Contains(j, "снова доступен") {
		t.Fatal(j)
	}
	// «только чтение» и ошибки ядра работают как раньше
	st = USBState{Mounts: map[string]bool{"APPS": true}}
	if j := texts(m.Tick(context.Background())); !strings.Contains(j, "только чтение") {
		t.Fatal(j)
	}
}
