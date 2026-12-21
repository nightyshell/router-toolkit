//go:build !no_tgbot && !no_storage

package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nightyshell/router-toolkit/internal/storage"
)

func fakeStorage(t *testing.T, inv []storage.DiskView) {
	oi, oo, ou, om, or, oin, ok := stInventory, stOpt, stUSB, stMissing, stRAM, stInspect, stKmsg
	t.Cleanup(func() { stInventory, stOpt, stUSB, stMissing, stRAM, stInspect, stKmsg = oi, oo, ou, om, or, oin, ok })
	stInventory = func() []storage.DiskView { return inv }
	stOpt = func() (storage.FSUsage, bool) {
		return storage.FSUsage{Dev: "/dev/ubi0_0", Dir: "/opt", Total: 66 << 20, Used: 60 << 20, Avail: 6 << 20}, true
	}
	stUSB = func() storage.USBInfo { return storage.USBInfo{Controllers: 1} }
	stMissing = func(...storage.PartPlan) []string { return []string{"parted", "mkswap"} }
	stRAM = func() int { return 128 }
	stInspect = func() []*storage.PartInfo { return nil }
	stKmsg = func(string) []storage.Finding { return nil }
	oh := stHasDir
	t.Cleanup(func() { stHasDir = oh })
	stHasDir = func(string) bool { return false }
}

func testInv() []storage.DiskView {
	opt := storage.Mount{Dev: "/dev/sda1", Dir: "/opt", FS: "ext4", Total: 1 << 30, Avail: 1 << 29, Free: 1 << 29}
	data := storage.Mount{Dev: "/dev/sdb1", Dir: "/tmp/mnt/DATA", FS: "ext4", Total: 20 << 30, Avail: 15 << 30, Free: 15 << 30}
	return []storage.DiskView{
		{Name: "sda", Dev: "/dev/sda", Model: "Stick", Size: 8 << 30, HostsOpt: true, Parts: []storage.PartView{
			{Dev: "/dev/sda1", Name: "sda1", Num: 1, Label: "APPS", FS: "ext4", Size: 1 << 30, Mount: &opt, IsOpt: true, Use: storage.UseApps},
			{Dev: "/dev/sda2", Name: "sda2", Num: 2, Label: "SWAP", FS: "swap", Size: 256 << 20, Swap: true, Use: storage.UseSwap}}},
		{Name: "sdb", Dev: "/dev/sdb", Vendor: "Acme", Model: "SSD", Transport: "usb", USB: "USB 3.0", Size: 32e9, Parts: []storage.PartView{
			{Dev: "/dev/sdb1", Name: "sdb1", Num: 1, Label: "DATA", FS: "ext4", Size: 20 << 30, Mount: &data, Use: storage.UseData},
			{Dev: "/dev/sdb2", Name: "sdb2", Num: 2, Label: "BACKUP", FS: "ext4", Size: 2 << 30, Use: storage.UseBackup}}},
	}
}

func flat(rows [][][2]string) string {
	var s []string
	for _, r := range rows {
		for _, b := range r {
			s = append(s, b[0]+"="+b[1])
		}
	}
	return strings.Join(s, " | ")
}

func TestStorageOverviewAndEmpty(t *testing.T) {
	fakeStorage(t, testInv())
	h, rows := storageView("")
	for _, w := range []string{"⚙️ Управление › 💾 Накопители и USB\n\n💾 <b>Встроенное хранилище</b> · UBIFS\n   🟦🟦🟦🟦🟦🟦🟦🟦🟦🟦\n└─ 🟦 ▰▰▰▰▰▰▰▰▰▱ 90% · 60.0 MiB / 66.0 MiB (свободно 6.0 MiB) · 🧩 Entware\n⚠️ Мало места",
		"💽 <b>sda</b> · Stick · 8.0 GiB\n   🟦🟩⬜⬜⬜⬜⬜⬜⬜⬜\n├─ 🟦 <code>sda1</code> «APPS» · ext4 · 🧩 Entware\n│  ▰▰▰▰▰▱▱▱▱▱ 50% · 512.0 MiB / 1.0 GiB\n├─ 🟩 <code>sda2</code> «SWAP» · swap · 256.0 MiB · ⚡ Swap (активен)\n└─ ⬜ Неразмечено · 6.8 GiB",
		"💽 <b>sdb</b> · Acme SSD · 29.8 GiB · USB 3.0\n   🟦🟦🟦🟦🟦🟦🟦🟩⬜⬜\n├─ 🟦 <code>sdb1</code> «DATA» · ext4 · 📂 Данные\n│  ▰▰▰▱▱▱▱▱▱▱ 25% · 5.0 GiB / 20.0 GiB\n├─ 🟩 <code>sdb2</code> «BACKUP» · ext4 · 2.0 GiB · 🛡 Бэкапы · не подключён\n└─ ⬜ Неразмечено · 7.8 GiB"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	if f := flat(rows); !strings.Contains(f, "💽 sda · 8.0 GiB=sv:d:sda") || !strings.Contains(f, "📊 Место в хранилище=c:storage_space") ||
		!strings.Contains(f, "🛡 Бэкапы=c:backup_list") || !strings.HasSuffix(f, "◀️ Назад=m:⚙️ Управление | 🏠 Меню=nm:") {
		t.Fatalf("кнопки: %s", f)
	}
	fakeStorage(t, nil)
	if h, _ := storageView(""); !strings.Contains(h, "USB-накопители не подключены") {
		t.Fatal(h)
	}
	stUSB = func() storage.USBInfo { return storage.USBInfo{} }
	if h, _ := storageView(""); !strings.Contains(h, "USB-портов не обнаружено") {
		t.Fatal(h)
	}
}

func TestStorageDiskAndPartitionGuards(t *testing.T) {
	fakeStorage(t, testInv())
	h, rows := storageView("d:sda")
	f := flat(rows)
	if !strings.Contains(h, "🧩 На диске работает Entware") || strings.Contains(f, "sv:w:") || strings.Contains(f, "sv:ej:") ||
		!strings.Contains(f, "sv:dg:sda") || !strings.Contains(h, "здесь Entware — защищён") || !strings.Contains(h, "⚡ swap включён") {
		t.Fatalf("диск с /opt: %s\n%s", h, f)
	}
	_, rows = storageView("p:sda1")
	if f := flat(rows); strings.Contains(f, "sa:um:") || strings.Contains(f, "sv:pf:") || strings.Contains(f, "sv:rl:") {
		t.Fatalf("раздел /opt без опасных кнопок: %s", f)
	}
	_, rows = storageView("p:sda2") // swap на диске с /opt: выключить можно, форматировать — нет
	if f := flat(rows); !strings.Contains(f, "⚡ Выключить swap=sa:s0:sda2") || strings.Contains(f, "sv:pf:") {
		t.Fatalf("swap: %s", f)
	}
	h, rows = storageView("d:sdb")
	f = flat(rows)
	if !strings.Contains(f, "🛠 Разметить диск=sv:w:sdb") || !strings.Contains(f, "⏏️ Безопасно извлечь=sv:ej:sdb") ||
		!strings.Contains(h, "🟦🟦🟦🟦🟦🟦🟦🟩⬜⬜\n\n🟦 <b>sdb1 «DATA»</b>") || !strings.Contains(h, "▰▰▰▱▱▱▱▱▱▱ 25% · занято 5.0 GiB из 20.0 GiB · свободно 15.0 GiB") || !strings.Contains(h, "⬜ Неразмечено · 7.8 GiB") || !strings.Contains(h, "⏏️ не подключён") {
		t.Fatalf("sdb: %s\n%s", h, f)
	}
	_, rows = storageView("p:sdb1")
	if f := flat(rows); !strings.Contains(f, "⏏️ Отключить=sa:um:sdb1") || !strings.Contains(f, "🧹 Форматировать=sv:pf:sdb1") ||
		!strings.Contains(f, "sa:fk:sdb1") || !strings.Contains(f, "sa:rw:sdb1") {
		t.Fatalf("sdb1: %s", f)
	}
	h, rows = storageView("pc:sdb2:e4:APPS")
	if !strings.Contains(h, "Все данные на sdb2 будут стёрты") || flat(rows) != "🧨 Стереть и отформатировать=sa:f:sdb2:e4:APPS | ✖️ Отмена=sv:p:sdb2" {
		t.Fatalf("подтверждение: %s %v", h, rows)
	}
	if h, rows := storageView("pc:sda1:e4:APPS"); !strings.Contains(h, "защищён") || strings.Contains(flat(rows), "sa:f:") {
		t.Fatal("подтверждение формата /opt должно отказывать")
	}
	if h, _ := storageView("d:sdz"); !strings.Contains(h, "не найден — накопитель отключён") {
		t.Fatal(h)
	}
	if h, _ := storageView("p:sdz1"); !strings.Contains(h, "не найден") {
		t.Fatal(h)
	}
}

func TestStorageWizardPreview(t *testing.T) {
	fakeStorage(t, testInv())
	h, rows := storageView("wl:sdb")
	if !strings.Contains(flat(rows), "sv:wp:sdb:asd") || !strings.Contains(h, "диск не изменится до подтверждения") {
		t.Fatalf("мастер: %s", flat(rows))
	}
	h, rows = storageView("wp:sdb:asd")
	for _, w := range []string{"1 · 📦 <b>APPS</b> · ext4 (журнал) · 2.0 GiB", "2 · ⚡ <b>SWAP</b> · swap · 256.0 MiB", "3 · 📂 <b>DATA</b> · ext4 (без журнала)",
		"📦 Будут установлены пакеты Entware: parted, swap-utils", "Подключённые разделы (sdb1) будут отключены", "Все данные на sdb будут стёрты"} {
		if !strings.Contains(h, w) {
			t.Fatalf("нет %q:\n%s", w, h)
		}
	}
	if strings.Contains(flat(rows), "sa:") {
		t.Fatal("первый шаг не выполняет")
	}
	h, rows = storageView("wc:sdb:asd")
	if !strings.Contains(h, "Последнее подтверждение") || flat(rows) != "🧨 Стереть sdb и разметить=sa:w:sdb:asd | ✖️ Отмена=sv:d:sdb" {
		t.Fatalf("финал: %v", rows)
	}
	if h, rows := storageView("wc:sda:abd"); strings.Contains(flat(rows), "sa:w:") || !strings.Contains(h, "размечать нельзя") {
		t.Fatal("диск с /opt не размечается")
	}
}

// Все данные кнопок всех экранов — ≤ 64 байт (лимит Telegram), даже с длинными метками.
func TestStorageCallbackLimit(t *testing.T) {
	fakeStorage(t, testInv())
	paths := []string{"", "d:sda", "d:sdb", "p:sda1", "p:sda2", "p:sdb1", "p:sdb2", "pf:sdb2", "pl:sdb2:e4", "pl:sdb2:ex", "pl:sdb2:sw",
		"pc:sdb2:e4:BACKUP", "rl:sdb1", "w:sdb", "wp:sdb:abd", "wc:sdb:abd", "dg:sdb", "ej:sdb", "ej:sda"}
	for _, p := range storage.Presets {
		paths = append(paths, "wp:sdb:"+p.ID, "wc:sdb:"+p.ID)
	}
	for _, p := range paths {
		_, rows := storageView(p)
		for _, r := range rows {
			for _, b := range r {
				if len(b[1]) > 64 || b[1] == "" {
					t.Fatalf("%s: %q", p, b[1])
				}
			}
		}
	}
}

var (
	tagRe  = regexp.MustCompile(`(?s)<code>.*?</code>|<pre>.*?</pre>|<[^>]+>`)
	bareRe = regexp.MustCompile(`(^|[^\p{L}\p{N}/:.])/[A-Za-z]`)
)

// bareCommand — путь вне <code>, который Telegram показал бы синей командой («/opt»).
func bareCommand(h string) string {
	return bareRe.FindString(tagRe.ReplaceAllString(h, ""))
}

func TestStorageNoBarePaths(t *testing.T) {
	fakeStorage(t, testInv())
	stInspect = func() []*storage.PartInfo {
		return []*storage.PartInfo{{Dev: "/dev/sdb1", Disk: "sdb", USBSpeed: "5000", Findings: []storage.Finding{{Severity: storage.Warn, Text: "файл /opt/etc/x и /tmp/mnt/DATA"}}}}
	}
	paths := []string{"", "d:sda", "d:sdb", "p:sda1", "p:sda2", "p:sdb1", "p:sdb2", "pf:sdb2", "pl:sdb2:e4", "pl:sdb2:ex", "pc:sdb2:e4:DATA",
		"rl:sdb1", "w:sdb", "wp:sdb:abd", "wc:sdb:asd", "dg:sdb", "ej:sdb", "ej:sda", "d:sdz"}
	for _, p := range paths {
		h, _ := storageView(p)
		if m := bareCommand(h); m != "" {
			t.Fatalf("%s: голый путь %q в\n%s", p, m, h)
		}
	}
	if bareCommand("Entware (/opt): x") == "" || bareCommand("<code>/opt</code> 4.2 МБ/с, 1.0 / 16.0") != "" {
		t.Fatal("проверка путей")
	}
	fakeUSB := func(dev string) string { return optName(storage.FSUsage{Dev: dev}) }
	if fakeUSB("/dev/ubi0_0") != "Встроенное хранилище (Entware)" || fakeUSB("/dev/sda1") != "Хранилище Entware (USB)" {
		t.Fatal("название хранилища")
	}
	if h, _ := storageView(""); !strings.Contains(h, "💽 <b>sdb</b> · Acme SSD · 29.8 GiB · USB 3.0") {
		t.Fatal(h)
	}
	if h, _ := storageView("d:sdb"); !strings.Contains(h, "<code>/dev/sdb</code> · USB 3.0") {
		t.Fatal(h)
	}
	if stActTitle("rw:sdb1") != "⚡ Тест скорости sdb1 (16 МБ)" || stActTitle("w:sdb:abd") != "🛠 Разметка sdb" {
		t.Fatal("заголовки действий")
	}
}

// Роли — по факту: Entware только там, где смонтирован /opt; каталоги rtk-backup/rtk-apps; swap с состоянием.
func TestStorageTreeRoles(t *testing.T) {
	m := func(dir string) *storage.Mount { return &storage.Mount{Dir: dir, Total: 4 << 30, Free: 3 << 30} }
	inv := []storage.DiskView{{Name: "sdc", Model: "Flash", Size: 20 << 30, USB: "USB 2.0", Parts: []storage.PartView{
		{Name: "sdc1", Label: "ENTWARE", FS: "ext4", Size: 4 << 30, Mount: m("/tmp/mnt/E"), Use: storage.UseApps},
		{Name: "sdc2", Label: "OPKG", FS: "ext4", Size: 4 << 30, Mount: m("/opt"), IsOpt: true},
		{Name: "sdc3", Label: "SWAP", FS: "swap", Size: 256 << 20, Use: storage.UseSwap},
		{Name: "sdc4", Label: "WIN", FS: "exfat", Size: 4 << 30, Mount: m("/tmp/mnt/W")},
		{Name: "sdc5", Label: "X", FS: "ext4", Size: 7808 << 20, Mount: m("/tmp/mnt/X")}}}}
	fakeStorage(t, inv)
	stOpt = func() (storage.FSUsage, bool) { return storage.FSUsage{Dev: "/dev/sdc2", FS: "ext4"}, true }
	stHasDir = func(p string) bool { return p == "/tmp/mnt/X/rtk-backup" || p == "/tmp/mnt/X/rtk-apps" }
	h, _ := storageView("")
	want := "💽 <b>sdc</b> · Flash · 20.0 GiB · USB 2.0\n   🟦🟦🟩🟩🟨🟪🟪🟧🟧🟧\n" +
		"├─ 🟦 <code>sdc1</code> «ENTWARE» · ext4 · 📦 Приложения\n│  ▰▰▰▱▱▱▱▱▱▱ 25% · 1.0 GiB / 4.0 GiB\n" +
		"├─ 🟩 <code>sdc2</code> «OPKG» · ext4 · 🧩 Entware\n│  ▰▰▰▱▱▱▱▱▱▱ 25% · 1.0 GiB / 4.0 GiB\n" +
		"├─ 🟨 <code>sdc3</code> «SWAP» · swap · 256.0 MiB · ⚡ Swap (выкл)\n" +
		"├─ 🟪 <code>sdc4</code> «WIN» · exFAT · 📂 Данные\n│  ▰▰▰▱▱▱▱▱▱▱ 25% · 1.0 GiB / 4.0 GiB\n" +
		"└─ 🟧 <code>sdc5</code> «X» · ext4 · 📦 Приложения · 🛡 Бэкапы\n   ▰▰▰▱▱▱▱▱▱▱ 25% · 1.0 GiB / 4.0 GiB"
	if !strings.Contains(h, want) || strings.Contains(h, "Встроенное хранилище") || strings.Count(h, "🧩 Entware") != 1 {
		t.Fatalf("дерево:\n%s", h)
	}
	if m := bareCommand(h); m != "" {
		t.Fatalf("голый путь %q", m)
	}
}

func TestDiskMapMath(t *testing.T) {
	const g = uint64(1 << 30)
	count := func(m string) int { return len([]rune(m)) }
	for _, c := range []struct {
		sizes []uint64
		disk  uint64
		want  string
	}{
		{nil, 8 * g, "⬜⬜⬜⬜⬜⬜⬜⬜⬜⬜"},
		{[]uint64{0, 0}, 8 * g, "⬜⬜⬜⬜⬜⬜⬜⬜⬜⬜"},
		{[]uint64{8 * g}, 8 * g, "🟦🟦🟦🟦🟦🟦🟦🟦🟦🟦"},
		{[]uint64{8*g - 10<<20}, 8 * g, "🟦🟦🟦🟦🟦🟦🟦🟦🟦🟦"},                      // хвост < 16 МиБ — не показываем
		{[]uint64{2 * g, 256 << 20, 29 * g}, 31*g + 256<<20, "🟦🟩🟨🟨🟨🟨🟨🟨🟨🟨"}, // маленький swap — 1 квадрат
		{[]uint64{1 * g}, 8 * g, "🟦⬜⬜⬜⬜⬜⬜⬜⬜⬜"},
		{[]uint64{1, 1, 1, 1, 1, 1, 1, 1}, 8, "🟦🟦🟩🟩🟨🟪🟧🟥🟫🟦"}, // цвета по кругу
	} {
		if m := diskMap(c.sizes, c.disk); m != c.want || count(m) != 10 {
			t.Fatalf("%v/%d: %s", c.sizes, c.disk, m)
		}
	}
	many := make([]uint64, 12)
	for i := range many {
		many[i] = g
	}
	if count(diskMap(many, 12*g)) != 10 {
		t.Fatal("больше 10 разделов — всё равно 10 квадратов")
	}
}

func TestFillBar(t *testing.T) {
	for _, c := range []struct {
		u, t uint64
		want string
	}{{0, 100, "▱▱▱▱▱▱▱▱▱▱ 0%"}, {50, 100, "▰▰▰▰▰▱▱▱▱▱ 50%"}, {82, 100, "▰▰▰▰▰▰▰▰▱▱ 82%"}, {100, 100, "▰▰▰▰▰▰▰▰▰▰ 100%"},
		{5, 100, "▰▱▱▱▱▱▱▱▱▱ 5%"}, {24 << 10, 3686 << 20, "▱▱▱▱▱▱▱▱▱▱ 0%"}, {5, 0, "▱▱▱▱▱▱▱▱▱▱ 0%"}, {300, 100, "▰▰▰▰▰▰▰▰▰▰ 100%"}} {
		if g := fillBar(c.u, c.t); g != c.want {
			t.Fatalf("%d/%d: %q", c.u, c.t, g)
		}
	}
}

func TestPartitionCardAndWizardMaps(t *testing.T) {
	inv := testInv()
	inv[0].Parts[1].SwapTotal, inv[0].Parts[1].SwapUsed = 256<<20, 64<<20
	fakeStorage(t, inv)
	h, _ := storageView("p:sdb1")
	if !strings.Contains(h, "▰▰▰▱▱▱▱▱▱▱ 25% · занято 5.0 GiB из 20.0 GiB · свободно 15.0 GiB") || bareCommand(h) != "" {
		t.Fatal(h)
	}
	if h, _ := storageView(""); !strings.Contains(h, "├─ 🟩 <code>sda2</code> «SWAP» · swap · ⚡ Swap (активен)\n│  ▰▰▰▱▱▱▱▱▱▱ 25% · 64.0 MiB / 256.0 MiB") {
		t.Fatal(h)
	}
	h, _ = storageView("wp:sdb:asd")
	if !strings.Contains(h, "\n🟦🟩🟨🟨🟨🟨🟨🟨🟨🟨\n🟦 1 · 📦 <b>APPS</b>") || !strings.Contains(h, "🟩 2 · ⚡ <b>SWAP</b>") || !strings.Contains(h, "🟨 3 · 📂 <b>DATA</b>") || bareCommand(h) != "" {
		t.Fatal(h)
	}
	t.Log("\n" + h)
	h, _ = storageView("")
	t.Log("\n" + h)
}
