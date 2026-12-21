//go:build !no_tgbot && !no_storage

package main

import (
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/storage"
)

func ctorCheck(t *testing.T, h string, rows [][][2]string) {
	t.Helper()
	if b := bareCommand(h); b != "" {
		t.Fatalf("голый путь %q:\n%s", b, h)
	}
	for _, r := range rows {
		for _, b := range r {
			if len(b[1]) > 64 {
				t.Fatalf("callback > 64: %q", b[1])
			}
		}
	}
}

func cbOf(t *testing.T, rows [][][2]string, label string) string {
	t.Helper()
	for _, r := range rows {
		for _, b := range r {
			if strings.HasPrefix(b[0], label) {
				return strings.TrimPrefix(b[1], "sv:")
			}
		}
	}
	t.Fatalf("нет кнопки %q в %s", label, flat(rows))
	return ""
}

func TestStorageConstructorFlow(t *testing.T) {
	fakeStorage(t, testInv())
	h, rows := storageView("w:sdb") // 29.8 GiB: APPS 1G + DATA
	ctorCheck(t, h, rows)
	for _, w := range []string{"<b>Конструктор разделов</b> · <code>/dev/sdb</code>", "🟦 1 · 📦 <b>APPS</b> · ext4 (журнал) · 1.0 GiB · 3%", "🟩 2 · 📂 <b>DATA</b> · ext4 (без журнала)"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	t.Log("\n" + h + "\n" + flat(rows))
	// включаем BACKUP и SWAP
	h, rows = storageView(cbOf(t, rows, "⬜ 🛡 BACKUP"))
	h, rows = storageView(cbOf(t, rows, "⬜ ⚡ SWAP"))
	ctorCheck(t, h, rows)
	if !strings.Contains(h, "🟨 3 · ⚡ <b>SWAP</b> · swap · 256.0 MiB") || !strings.Contains(h, "износ флешки") {
		t.Fatal(h)
	}
	// добавляем DATA2 — карта меняется
	before := strings.Split(h, "\n")[4]
	h, rows = storageView(cbOf(t, rows, "➕ Добавить DATA"))
	ctorCheck(t, h, rows)
	if !strings.Contains(h, "📂 <b>DATA2</b>") || strings.Split(h, "\n")[4] == before || !strings.Contains(h, "Какую ФС выбрать для DATA") {
		t.Fatal(h)
	}
	// правка DATA2: подсказка ФС, переключение ext4 → exFAT → NTFS
	h, rows = storageView(cbOf(t, rows, "ФС: ext4"))
	h, rows = storageView(cbOf(t, rows, "ФС: exFAT"))
	ctorCheck(t, h, rows)
	for _, w := range []string{"ФС: <b>NTFS</b>", "<b>ext4</b> (без журнала) — быстрее всех", "<b>exFAT</b> — для переносной флешки", "<b>NTFS</b> — для внешнего HDD/SSD"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	t.Log("\n" + h + "\n" + flat(rows))
	// рост DATA2 на шаг (512M на 29.8 GiB) — у DATA убавилось
	mapBefore := strings.Split(h, "\n")[4]
	h, rows = storageView(cbOf(t, rows, "➕ +2G"))
	if strings.Split(h, "\n")[4] == mapBefore && !strings.Contains(h, "DATA2</b> · NTFS") {
		t.Fatal(h)
	}
	dr := stDraftGet(testInv()[1], false)
	if err := dr.Valid(); err != nil || dr.UsedMiB() != dr.UsableMiB() {
		t.Fatalf("%v %+v", err, dr.Parts)
	}
	// служебный раздел: ФС не меняется
	h, rows = storageView("wz:sdb:e:0")
	if !strings.Contains(h, "ext4 с журналом (оптимальная, тип ФС не меняется)") || strings.Contains(flat(rows), "ФС: ") || strings.Contains(h, "Какую ФС выбрать") {
		t.Fatal(h)
	}
	// подтверждение
	h, rows = storageView("wk:sdb")
	ctorCheck(t, h, rows)
	for _, w := range []string{"<b>Итоговая таблица</b>", "DATA2</b> · NTFS", "Все данные на sdb будут стёрты", "Подключённые разделы (sdb1) будут отключены"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	h, rows = storageView("wf:sdb")
	if !strings.Contains(flat(rows), "sa:wd:sdb") {
		t.Fatal(flat(rows))
	}
	// повторный вход сбрасывает черновик
	h, _ = storageView("w:sdb")
	if strings.Contains(h, "DATA2") {
		t.Fatal("черновик не сброшен")
	}
	if p := stDraftGet(testInv()[1], false).Plan(); p[0].Label != "APPS" || !p[0].Journal {
		t.Fatalf("%+v", p)
	}
	// весь диск exFAT
	h, _ = storageView("wz:sdb:p:ex")
	if !strings.Contains(h, "🟦 1 · 📂 <b>DATA</b> · exFAT") || !strings.Contains(h, "🟦🟦🟦🟦🟦🟦🟦🟦🟦🟦") {
		t.Fatal(h)
	}
	// мусорные данные кнопок не ломают черновик
	for _, p := range []string{"wz:sdb:g:9:100", "wz:sdb:g:0:x", "wz:sdb:x:-1", "wz:sdb:f:0", "wz:sdb:t:z", "wz:sdb:p:zz"} {
		storageView(p)
		if err := stDraftGet(testInv()[1], false).Valid(); err != nil {
			t.Fatal(p, err)
		}
	}
	// защищённый диск
	if h, _ := storageView("w:sda"); !strings.Contains(h, "🔒") {
		t.Fatal(h)
	}
}

func TestStorageNTFSDeps(t *testing.T) {
	if storage.FormatTools(storage.FmtNTFS)[0] != "mkntfs" || strings.Join(storage.FormatArgs("/dev/sdx1", storage.FmtNTFS, "DATA"), " ") != "mkntfs -Q -F -L DATA /dev/sdx1" {
		t.Fatal("ntfs")
	}
}

func TestStorageConstructorJournal(t *testing.T) {
	fakeStorage(t, testInv())
	h, rows := storageView("w:sdb")
	ctorCheck(t, h, rows)
	if !strings.Contains(h, "📓 Журнал APPS/BACKUP: <b>вкл</b>\n<blockquote expandable>💡 <b>Зачем нужен журнал ext4</b>") || !strings.Contains(h, "(e2fsck)") {
		t.Fatal(h)
	}
	h, rows = storageView(cbOf(t, rows, "📓 Журнал APPS/BACKUP: вкл"))
	ctorCheck(t, h, rows)
	if !strings.Contains(h, "🟦 1 · 📦 <b>APPS</b> · ext4 (без журнала)") || !strings.Contains(flat(rows), "📓 Журнал APPS/BACKUP: выкл") {
		t.Fatal(h)
	}
	h, rows = storageView("wz:sdb:e:0")
	ctorCheck(t, h, rows)
	if !strings.Contains(h, "ФС: ext4 без журнала") || !strings.Contains(h, "Зачем нужен журнал ext4") {
		t.Fatal(h)
	}
	t.Log("\n" + h + "\n" + flat(rows))
	h, rows = storageView(cbOf(t, rows, "📓 Журнал: выкл → вкл"))
	if !strings.Contains(h, "ФС: ext4 с журналом") || !strings.Contains(h, "◀️") {
		t.Fatal(h)
	}
	// без APPS/BACKUP переключателя нет
	h, rows = storageView("wz:sdb:p:e4")
	if strings.Contains(h, "Журнал APPS") || strings.Contains(flat(rows), "📓") {
		t.Fatal(h)
	}
	h, rows = storageView("wz:sdb:p:e4") // APPS выкл → вкл
	h, rows = storageView("wz:sdb:t:a")
	if !strings.Contains(flat(rows), "📓 Журнал APPS/BACKUP") {
		t.Fatal(flat(rows))
	}
}
