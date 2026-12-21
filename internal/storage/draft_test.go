package storage

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
)

func mustValid(t *testing.T, d *Draft, op string) {
	t.Helper()
	if err := d.Valid(); err != nil {
		t.Fatalf("%s: %v (%+v)", op, err, d.Parts)
	}
}

func TestDraftDefaultsAndFixedFS(t *testing.T) {
	d := NewDraft(4 << 30)
	mustValid(t, d, "new")
	if len(d.Parts) != 2 || d.Parts[0].Role != RoleApps || d.Parts[0].MiB != 512 || d.Parts[0].FS != "ext4" || d.FreeMiB() != 0 {
		t.Fatalf("%+v free %d", d.Parts, d.FreeMiB())
	}
	if NewDraft(64 << 30).Parts[0].MiB != 1024 {
		t.Fatal("APPS 1 ГиБ на дисках > 8 ГиБ")
	}
	if !d.Toggle(RoleBackup) || !d.Toggle(RoleSwap) {
		t.Fatal("toggle")
	}
	mustValid(t, d, "toggle")
	want := []string{"APPS", "BACKUP", "SWAP", "DATA"}
	for i, w := range want {
		if d.Label(i) != w {
			t.Fatalf("порядок: %+v", d.Parts)
		}
	}
	if d.Parts[1].MiB != 512 || d.Parts[2].MiB != 256 || d.Parts[2].FS != "linux-swap" {
		t.Fatalf("%+v", d.Parts)
	}
	if d.SetFS(0, "exfat") || d.SetFS(2, "ext4") || !d.SetFS(3, "exfat") || d.Parts[3].FS != "exfat" || !d.SetFS(3, "ext4") {
		t.Fatal("ФС меняется только у DATA")
	}
	if NewDraft(200<<20) != nil {
		t.Fatal("слишком маленький диск")
	}
}

func TestDraftLinkedSpace(t *testing.T) {
	d := NewDraft(8 << 30) // usable 8184
	u := d.UsableMiB()
	if u != 8184 {
		t.Fatal(u)
	}
	// рост APPS забирает место у DATA
	d.Resize(0, 1024)
	mustValid(t, d, "grow")
	if d.Parts[0].MiB != 1536 || d.Parts[1].MiB != u-1536 {
		t.Fatalf("%+v", d.Parts)
	}
	// уменьшение возвращает DATA
	d.Resize(0, -2048)
	mustValid(t, d, "shrink")
	if d.Parts[0].MiB != 256 || d.UsedMiB() != u {
		t.Fatalf("%+v", d.Parts)
	}
	// DATA2 делит самый большой DATA пополам
	d.AddData()
	mustValid(t, d, "add")
	if d.Label(2) != "DATA2" || d.Parts[1].MiB+d.Parts[2].MiB != u-256 || d.Parts[2].MiB != (u-256)/2/4*4 {
		t.Fatalf("%+v", d.Parts)
	}
	d.AddData()
	if d.Label(3) != "DATA3" || d.UsedMiB() != u {
		t.Fatalf("%+v", d.Parts)
	}
	// рост DATA3 сверх всего — упирается в минимумы соседей
	d.Resize(3, 1<<20)
	mustValid(t, d, "grow max")
	if d.Parts[0].MiB != 256 || d.Parts[1].MiB != 256 || d.Parts[2].MiB != 256 || d.UsedMiB() != u {
		t.Fatalf("%+v", d.Parts)
	}
	// удаление возвращает место DATA
	d.Remove(1)
	mustValid(t, d, "remove")
	if d.UsedMiB() != u || d.Label(2) != "DATA2" {
		t.Fatalf("%+v", d.Parts)
	}
	// без других DATA освобождённое остаётся неразмеченным
	d.WholeDisk("exfat")
	d.Resize(0, -1024)
	if d.FreeMiB() != 1024 || d.Parts[0].FS != "exfat" {
		t.Fatalf("%+v", d.Parts)
	}
	// новый DATA берёт неразмеченное
	d.AddData()
	if d.Parts[1].MiB != 1024 || d.FreeMiB() != 0 {
		t.Fatalf("%+v", d.Parts)
	}
	// SWAP не больше 1 ГиБ
	d.Toggle(RoleSwap)
	i := d.index(RoleSwap)
	d.Resize(i, 4096)
	if d.Parts[i].MiB != 1024 {
		t.Fatalf("%+v", d.Parts)
	}
	if !d.Remove(0) || d.Remove(-1) {
		t.Fatal("remove")
	}
	for len(d.Parts) > 1 {
		d.Remove(0)
	}
	if d.Remove(0) {
		t.Fatal("последний раздел убрать нельзя")
	}
	if NewDraft(8<<30).DataCount() != 1 {
		t.Fatal()
	}
	e := NewDraft(64 << 30)
	for e.AddData() {
	}
	if e.DataCount() != DraftMaxData {
		t.Fatal(e.DataCount())
	}
}

func TestDraftInvariantsRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, size := range []uint64{1 << 30, 4 << 30, 8<<30 + 123<<20, 30 << 30, 128 << 30, 1 << 40} {
		d := NewDraft(size)
		for n := 0; n < 3000; n++ {
			i := 0
			if len(d.Parts) > 0 {
				i = r.Intn(len(d.Parts))
			}
			step := int64(DraftStepMiB(size, d.Parts[i].Role)) * int64(r.Intn(9)-4)
			switch r.Intn(7) {
			case 0:
				d.Toggle([]string{RoleApps, RoleBackup, RoleSwap}[r.Intn(3)])
			case 1:
				d.AddData()
			case 2:
				d.Remove(i)
			case 3:
				d.SetFS(i, []string{"ext4", "exfat"}[r.Intn(2)])
			case 4:
				d.WholeDisk("ext4")
			default:
				d.Resize(i, step)
			}
			mustValid(t, d, "random")
		}
	}
}

func TestDraftPlan(t *testing.T) {
	d := NewDraft(16 << 30)
	d.Toggle(RoleBackup)
	d.Toggle(RoleSwap)
	d.AddData()
	d.SetFS(4, "exfat")
	p := d.Plan()
	labels := []string{"APPS", "BACKUP", "SWAP", "DATA", "DATA2"}
	start := uint64(4)
	for i, x := range p {
		if x.Label != labels[i] || x.Num != i+1 || x.StartMiB != start || x.EndMiB != start+x.SizeBytes/mib || x.StartMiB%4 != 0 {
			t.Fatalf("%d: %+v", i, x)
		}
		start = x.EndMiB
	}
	if !p[0].Journal || !p[1].Journal || p[2].FS != "linux-swap" || p[3].Journal || p[3].FS != "ext4" || p[4].FS != "exfat" || start > DraftEnd(16<<30) {
		t.Fatalf("%+v", p)
	}
	// через PlanOptions.Custom; на меньшем диске — отказ
	if got := Plan(PlanOptions{DiskBytes: 16 << 30, Custom: p}); len(got) != 5 || got[4].EndMiB != start {
		t.Fatalf("%+v", got)
	}
	if Plan(PlanOptions{DiskBytes: 8 << 30, Custom: p}) != nil {
		t.Fatal("таблица больше диска")
	}
	steps := PrepareSteps("sdx", p, true)
	if steps[0][3] != "mklabel" || steps[5][6] != "DATA2" || steps[5][7] != "ntfs" {
		t.Fatalf("%v", steps[5])
	}
	if DraftStepMiB(4<<30, RoleData) != 256 || DraftStepMiB(30<<30, RoleData) != 512 || DraftStepMiB(100<<30, RoleData) != 1024 || DraftStepMiB(1<<40, RoleData) != 2048 || DraftStepMiB(1<<40, RoleSwap) != 128 {
		t.Fatal("шаг")
	}
}

func TestDraftNTFS(t *testing.T) {
	d := NewDraft(32 << 30)
	if !d.SetFS(1, "ntfs") || DataFSNext("ext4") != "exfat" || DataFSNext("exfat") != "ntfs" || DataFSNext("ntfs") != "ext4" || d.SetFS(0, "ntfs") || d.SetFS(1, "xfs") {
		t.Fatal("ntfs fs switch")
	}
	mustValid(t, d, "ntfs")
	p := d.Plan()
	if p[1].FS != "ntfs" || p[1].Journal {
		t.Fatalf("%+v", p[1])
	}
	st := PrepareSteps("sdx", p, true)
	if st[2][7] != "ntfs" || strings.Join(st[len(st)-1], " ") != "mkntfs -Q -F -L DATA /dev/sdx2" {
		t.Fatalf("%v", st)
	}
	miss := MissingTools(p...)
	if !slices.Contains(miss, "mkntfs") {
		t.Fatalf("%v", miss)
	}
	d.WholeDisk("ntfs")
	if d.Parts[0].FS != "ntfs" {
		t.Fatal()
	}
}

func TestDraftServiceJournal(t *testing.T) {
	d := NewDraft(16 << 30)
	d.Toggle(RoleBackup)
	if !d.ServiceJournal || !d.Plan()[0].Journal || !d.Plan()[1].Journal {
		t.Fatal("по умолчанию журнал включён")
	}
	d.ToggleJournal()
	p := d.Plan()
	if d.ServiceJournal || p[0].Journal || p[1].Journal || p[2].Journal || p[0].Note != "ext4 без журнала, noatime" {
		t.Fatalf("%+v", p)
	}
	st := PrepareSteps("sdx", p, true)
	for _, s := range st[len(st)-3 : len(st)-1] { // APPS, BACKUP
		if !strings.Contains(strings.Join(s, " "), "^has_journal") {
			t.Fatalf("%v", s)
		}
	}
	if got := Plan(PlanOptions{DiskBytes: 16 << 30, Custom: p}); got[0].Journal || got[1].Journal {
		t.Fatal("Custom теряет журнал")
	}
	d.ToggleJournal()
	st = PrepareSteps("sdx", d.Plan(), true)
	if strings.Contains(strings.Join(st[len(st)-3], " "), "^has_journal") || !strings.Contains(strings.Join(st[len(st)-1], " "), "^has_journal") {
		t.Fatalf("%v", st)
	}
}
