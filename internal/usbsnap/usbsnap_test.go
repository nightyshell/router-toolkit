package usbsnap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var (
	diskA = Disk{Dev: "sda", Model: "Stick", Vendor: "V", Serial: "S1", Size: 4 << 30}
	diskB = Disk{Dev: "sda", Model: "Other", Vendor: "W", Serial: "S2", Size: 32 << 30}
	partA = Part{Dev: "sda1", UUID: "uuid-a", Label: "APPS", FS: "ext4", Mount: "/tmp/mnt/uuid-a"}
	partN = Part{Dev: "sda2", UUID: "uuid-new", Label: "EXT4-X", FS: "ext4", Mount: "/tmp/mnt/uuid-new"}
	appZ  = App{ID: "z2k", Name: "z2k", Mount: "/tmp/mnt/uuid-a", UUID: "uuid-a", Kind: "catalog"}
)

func live(d []Disk, p []Part, a []App, broken ...App) Live {
	return Live{State: State{Disks: d, Parts: p, Apps: a}, Broken: broken}
}

func newT(t *testing.T) (*Tracker, string) {
	p := filepath.Join(t.TempDir(), "lib/usb-state.json")
	return New(p), p
}

func join(s []string) string { return strings.Join(s, " | ") }

func TestFirstRunSilentAndNoWriteWhenUnchanged(t *testing.T) {
	tr, p := newT(t)
	l := live([]Disk{diskA}, []Part{partA}, []App{appZ})
	if ev := tr.Step(l, false); len(ev) != 0 {
		t.Fatal(ev)
	}
	st, _ := os.Stat(p)
	if st == nil {
		t.Fatal("снимок не создан")
	}
	if w, _ := Save(p, l.State); w {
		t.Fatal("без изменений писать нельзя")
	}
	tr2 := New(p) // перезапуск демона
	if ev := tr2.Step(l, false); len(ev) != 0 {
		t.Fatal(ev)
	}
}

func TestUnplugAcrossRebootAndReturn(t *testing.T) {
	tr, p := newT(t)
	tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	tr = New(p) // роутер перезагрузился, флешку вынули
	ev := tr.Step(live(nil, nil, nil), false)
	if len(ev) != 1 || !strings.Contains(ev[0], "USB-накопитель извлечён") || !strings.Contains(ev[0], "z2k") {
		t.Fatal(ev)
	}
	if ev := tr.Step(live(nil, nil, nil), false); len(ev) != 0 {
		t.Fatal("повтор:", ev)
	}
	tr = New(p)
	if ev := tr.Step(live(nil, nil, nil), false); len(ev) != 0 {
		t.Fatal("повтор после перезапуска:", ev)
	}
	ev = tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	if len(ev) != 1 || !strings.Contains(ev[0], "Прежний USB-накопитель снова подключён") {
		t.Fatal(ev)
	}
	if ev := tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false); len(ev) != 0 {
		t.Fatal(ev)
	}
}

func TestExternalFormatOnce(t *testing.T) {
	tr, p := newT(t)
	tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	tr = New(p)
	ev := tr.Step(live([]Disk{diskA}, []Part{partN}, nil, App{ID: "z2k", Name: "z2k"}), false)
	if len(ev) != 1 || !strings.Contains(ev[0], "отформатирован или переразмечен вне rtk") ||
		!strings.Contains(ev[0], "«APPS» → «EXT4-X»") || !strings.Contains(ev[0], "стёрты") {
		t.Fatal(ev)
	}
	tr = New(p)
	if ev := tr.Step(live([]Disk{diskA}, []Part{partN}, nil), false); len(ev) != 0 {
		t.Fatal("повтор:", ev)
	}
}

func TestDifferentStick(t *testing.T) {
	tr, _ := newT(t)
	tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	ev := tr.Step(live([]Disk{diskB}, []Part{partN}, nil), false)
	if len(ev) != 1 || !strings.Contains(ev[0], "другой USB-накопитель") || !strings.Contains(ev[0], "z2k") {
		t.Fatal(ev)
	}
}

func TestAppErasedWhileMounted(t *testing.T) {
	tr, _ := newT(t)
	tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	ev := tr.Step(live([]Disk{diskA}, []Part{partA}, nil), false)
	if len(ev) != 1 || !strings.Contains(ev[0], "z2k на USB пропало или повреждено нештатно") {
		t.Fatal(ev)
	}
	if ev := tr.Step(live([]Disk{diskA}, []Part{partA}, nil), false); len(ev) != 0 {
		t.Fatal("повтор:", ev)
	}
}

func TestIntentionalOpsNoAlert(t *testing.T) {
	tr, p := newT(t)
	tr.Step(live([]Disk{diskA}, []Part{partA}, []App{appZ}), false)
	// форматирование из rtk
	tr.Step(live([]Disk{diskA}, nil, nil), true)
	if ev := tr.Step(live([]Disk{diskA}, []Part{partN}, nil), false); len(ev) != 0 {
		t.Fatal(ev)
	}
	// удаление утилиты из rtk
	tr.Step(live([]Disk{diskA}, []Part{partN}, []App{{ID: "z2k", Name: "z2k", UUID: "uuid-new"}}), false)
	tr.Step(live([]Disk{diskA}, []Part{partN}, []App{{ID: "z2k", Name: "z2k", UUID: "uuid-new"}}), true)
	if ev := tr.Step(live([]Disk{diskA}, []Part{partN}, nil), false); len(ev) != 0 {
		t.Fatal(ev)
	}
	s, _ := Load(p)
	if len(s.Apps) != 0 || s.Parts[0].UUID != "uuid-new" {
		t.Fatal(s)
	}
}

func TestSinglePartitionDropLeftToOldWatcher(t *testing.T) {
	tr, _ := newT(t)
	p2 := Part{Dev: "sda2", UUID: "uuid-b", Label: "DATA", Mount: "/tmp/mnt/uuid-b"}
	tr.Step(live([]Disk{diskA}, []Part{partA, p2}, nil), false)
	if ev := tr.Step(live([]Disk{diskA}, []Part{partA}, nil), false); len(ev) != 0 {
		t.Fatal("об отдельном разделе сообщает прежний сторож:", join(ev))
	}
}

func TestPartsFromMountsAndLabelLinks(t *testing.T) {
	d := t.TempDir()
	mnt := filepath.Join(d, "mnt")
	os.MkdirAll(filepath.Join(mnt, "uuid-a"), 0o755)
	os.Symlink("uuid-a", filepath.Join(mnt, "APPS"))
	mf := filepath.Join(d, "mounts")
	os.WriteFile(mf, []byte("/dev/sda1 "+filepath.Join(mnt, "uuid-a")+" ext4 rw,noexec 0 0\nubi /storage ubifs rw 0 0\n"), 0o644)
	ps := Parts(mf, mnt)
	if len(ps) != 1 || ps[0].UUID != "uuid-a" || ps[0].Label != "APPS" || ps[0].RO {
		t.Fatalf("%+v", ps)
	}
}
