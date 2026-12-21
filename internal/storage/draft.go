package storage

import (
	"fmt"
	"sort"
)

// Конструктор разметки: служебные разделы (APPS, BACKUP, SWAP) с неизменяемой оптимальной ФС и до
// DraftMaxData разделов DATA (ext4 без журнала или exFAT). Место «сохраняется»: сумма разделов никогда
// не превышает полезный объём, рост одного раздела забирает место у других, освобождённое — отдаётся DATA.

// DraftMaxData — сколько разделов DATA можно добавить.
const DraftMaxData = 4

// DraftPart — раздел черновика. FS: "ext4" | "exfat" | "ntfs" | "linux-swap"; MiB — кратно 4.
type DraftPart struct {
	Role string
	FS   string
	MiB  uint64
}

// Draft — черновик разметки диска.
type Draft struct {
	DiskBytes uint64
	Parts     []DraftPart
	// ServiceJournal — журнал ext4 у APPS и BACKUP (вместе); DATA всегда без журнала, SWAP — swap.
	ServiceJournal bool
}

var draftOrder = map[string]int{RoleApps: 0, RoleBackup: 1, RoleSwap: 2, RoleData: 3}

// DraftMinMiB — минимальный размер раздела роли.
func DraftMinMiB(role string) uint64 {
	if role == RoleSwap {
		return 128
	}
	return 256
}

func draftMaxMiB(role string) uint64 {
	if role == RoleSwap {
		return 1024
	}
	return 1 << 40
}

// DraftEnd — конец полезной области (МиБ): 4 МиБ запаса в хвосте под резервную GPT, как в Plan.
func DraftEnd(diskBytes uint64) uint64 {
	t := diskBytes / mib
	if t < 32 {
		return 0
	}
	return align4(t - 4)
}

// UsableMiB — полезный объём: от 4 МиБ до DraftEnd.
func (d *Draft) UsableMiB() uint64 {
	e := DraftEnd(d.DiskBytes)
	if e <= alignMiB {
		return 0
	}
	return e - alignMiB
}

// UsedMiB — сумма размеров разделов.
func (d *Draft) UsedMiB() uint64 {
	var s uint64
	for _, p := range d.Parts {
		s += p.MiB
	}
	return s
}

// FreeMiB — неразмеченное место.
func (d *Draft) FreeMiB() uint64 {
	u, s := d.UsableMiB(), d.UsedMiB()
	if s >= u {
		return 0
	}
	return u - s
}

// DraftStepMiB — шаг изменения размера: чистый и пропорциональный диску (для SWAP — 128 МиБ).
func DraftStepMiB(diskBytes uint64, role string) uint64 {
	if role == RoleSwap {
		return 128
	}
	g := diskBytes >> 30
	switch {
	case g <= 8:
		return 256
	case g <= 32:
		return 512
	case g <= 128:
		return 1024
	}
	return 2048
}

func defaultMiB(role string, diskBytes uint64) uint64 {
	switch role {
	case RoleApps:
		if diskBytes > 8<<30 {
			return 1024
		}
		return 512
	case RoleBackup:
		return 512
	case RoleSwap:
		return 256
	}
	return 256
}

func roleFS(role string) string {
	if role == RoleSwap {
		return "linux-swap"
	}
	return "ext4"
}

// NewDraft — APPS (по умолчанию) + DATA ext4 на весь остаток. nil — диск слишком мал.
func NewDraft(diskBytes uint64) *Draft {
	d := &Draft{DiskBytes: diskBytes, ServiceJournal: true}
	if d.UsableMiB() < DraftMinMiB(RoleApps)+DraftMinMiB(RoleData) {
		return nil
	}
	d.Parts = []DraftPart{{Role: RoleData, FS: "ext4", MiB: align4(d.UsableMiB())}}
	d.Toggle(RoleApps)
	return d
}

// DataFS — допустимая ФС раздела DATA.
func DataFS(fs string) bool { return fs == "ext4" || fs == "exfat" || fs == "ntfs" }

// DataFSNext — следующая ФС DATA по кругу: ext4 → exFAT → NTFS.
func DataFSNext(fs string) string {
	switch fs {
	case "ext4":
		return "exfat"
	case "exfat":
		return "ntfs"
	}
	return "ext4"
}

// WholeDisk — один раздел DATA на весь диск с ФС fs.
func (d *Draft) WholeDisk(fs string) {
	if !DataFS(fs) {
		fs = "ext4"
	}
	d.Parts = []DraftPart{{Role: RoleData, FS: fs, MiB: align4(d.UsableMiB())}}
}

// ToggleJournal включает/выключает журнал ext4 у APPS и BACKUP сразу.
func (d *Draft) ToggleJournal() { d.ServiceJournal = !d.ServiceJournal }

// HasJournaled — есть ли APPS или BACKUP (к ним относится переключатель журнала).
func (d *Draft) HasJournaled() bool { return d.Has(RoleApps) || d.Has(RoleBackup) }

// Has — есть ли раздел роли.
func (d *Draft) Has(role string) bool { return d.index(role) >= 0 }

func (d *Draft) index(role string) int {
	for i, p := range d.Parts {
		if p.Role == role {
			return i
		}
	}
	return -1
}

// DataCount — сколько разделов DATA.
func (d *Draft) DataCount() int {
	n := 0
	for _, p := range d.Parts {
		if p.Role == RoleData {
			n++
		}
	}
	return n
}

// Label — метка раздела i: APPS, BACKUP, SWAP, DATA, DATA2…
func (d *Draft) Label(i int) string {
	p := d.Parts[i]
	if p.Role != RoleData {
		return roleLabel[p.Role]
	}
	n := 0
	for j := 0; j <= i; j++ {
		if d.Parts[j].Role == RoleData {
			n++
		}
	}
	if n == 1 {
		return "DATA"
	}
	return fmt.Sprintf("DATA%d", n)
}

// largestData — индекс самого большого DATA, кроме skip (-1 — нет). При равенстве — последний.
func (d *Draft) largestData(skip int) int {
	best := -1
	for i, p := range d.Parts {
		if i != skip && p.Role == RoleData && (best < 0 || p.MiB >= d.Parts[best].MiB) {
			best = i
		}
	}
	return best
}

// take освобождает до need МиБ для раздела skip: сначала неразмеченное, потом сжатие других разделов
// (сначала самый большой DATA, затем остальные по убыванию запаса), не ниже их минимума. Возвращает, сколько добыто.
func (d *Draft) take(need uint64, skip int) uint64 {
	got := min(need, d.FreeMiB())
	order := make([]int, 0, len(d.Parts))
	for i := range d.Parts {
		if i != skip {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, pb := d.Parts[order[a]], d.Parts[order[b]]
		if (pa.Role == RoleData) != (pb.Role == RoleData) {
			return pa.Role == RoleData
		}
		return pa.MiB-DraftMinMiB(pa.Role) > pb.MiB-DraftMinMiB(pb.Role)
	})
	for _, j := range order {
		if got >= need {
			break
		}
		p := &d.Parts[j]
		room := p.MiB - DraftMinMiB(p.Role)
		c := align4down(min(room, need-got))
		p.MiB -= c
		got += c
	}
	return got
}

func align4down(v uint64) uint64 { return v / alignMiB * alignMiB }

// give отдаёт освобождённые МиБ самому большому DATA (кроме skip); нет DATA — остаются неразмеченными.
func (d *Draft) give(v uint64, skip int) {
	if j := d.largestData(skip); j >= 0 && v > 0 {
		d.Parts[j].MiB += v
	}
}

// Toggle включает/выключает служебный раздел (APPS/BACKUP/SWAP).
func (d *Draft) Toggle(role string) bool {
	if role != RoleApps && role != RoleBackup && role != RoleSwap {
		return false
	}
	if i := d.index(role); i >= 0 {
		return d.Remove(i)
	}
	want := align4(defaultMiB(role, d.DiskBytes))
	got := d.take(want, -1)
	if got < DraftMinMiB(role) {
		d.give(got, -1) // не хватило — вернуть как было
		return false
	}
	p := DraftPart{Role: role, FS: roleFS(role), MiB: got}
	pos := len(d.Parts)
	for i, q := range d.Parts {
		if draftOrder[q.Role] > draftOrder[role] {
			pos = i
			break
		}
	}
	d.Parts = append(d.Parts[:pos], append([]DraftPart{p}, d.Parts[pos:]...)...)
	return true
}

// AddData добавляет раздел DATA: из неразмеченного места или половина самого большого DATA.
func (d *Draft) AddData() bool {
	if d.DataCount() >= DraftMaxData {
		return false
	}
	min := DraftMinMiB(RoleData)
	sz := align4down(d.FreeMiB())
	if sz < min {
		j := d.largestData(-1)
		if j < 0 || d.Parts[j].MiB < 2*min {
			return false
		}
		half := align4down(d.Parts[j].MiB / 2)
		d.Parts[j].MiB -= half
		sz = half
	}
	d.Parts = append(d.Parts, DraftPart{Role: RoleData, FS: "ext4", MiB: sz})
	return true
}

// Remove убирает раздел i (последний оставшийся — нельзя); место уходит DATA.
func (d *Draft) Remove(i int) bool {
	if i < 0 || i >= len(d.Parts) || len(d.Parts) <= 1 {
		return false
	}
	v := d.Parts[i].MiB
	d.Parts = append(d.Parts[:i], d.Parts[i+1:]...)
	d.give(v, -1)
	return true
}

// Resize меняет размер раздела i на delta МиБ (с учётом минимума/максимума и места на диске).
func (d *Draft) Resize(i int, delta int64) bool {
	if i < 0 || i >= len(d.Parts) || delta == 0 {
		return false
	}
	p := &d.Parts[i]
	if delta > 0 {
		need := align4down(min(uint64(delta), draftMaxMiB(p.Role)-min(p.MiB, draftMaxMiB(p.Role))))
		got := d.take(need, i)
		d.Parts[i].MiB += got
		return got > 0
	}
	dec := align4down(min(uint64(-delta), p.MiB-DraftMinMiB(p.Role)))
	if dec == 0 {
		return false
	}
	p.MiB -= dec
	d.give(dec, i)
	return true
}

// SetFS меняет ФС раздела DATA ("ext4" без журнала ⇄ "exfat"); у служебных разделов ФС не меняется.
func (d *Draft) SetFS(i int, fs string) bool {
	if i < 0 || i >= len(d.Parts) || d.Parts[i].Role != RoleData || !DataFS(fs) {
		return false
	}
	d.Parts[i].FS = fs
	return true
}

// Valid — инварианты: сумма ≤ полезного объёма, каждый ≥ минимума и кратен 4 МиБ, ФС служебных — фиксирована.
func (d *Draft) Valid() error {
	if len(d.Parts) == 0 {
		return fmt.Errorf("нет разделов")
	}
	if d.UsedMiB() > d.UsableMiB() {
		return fmt.Errorf("разделы (%d МиБ) больше диска (%d МиБ)", d.UsedMiB(), d.UsableMiB())
	}
	for i, p := range d.Parts {
		if p.MiB < DraftMinMiB(p.Role) || p.MiB%alignMiB != 0 || p.MiB > draftMaxMiB(p.Role) {
			return fmt.Errorf("раздел %s: размер %d МиБ", d.Label(i), p.MiB)
		}
		if p.Role != RoleData && p.FS != roleFS(p.Role) || p.Role == RoleData && !DataFS(p.FS) {
			return fmt.Errorf("раздел %s: ФС %s", d.Label(i), p.FS)
		}
	}
	return nil
}

// Plan — таблица разделов для PrepareWithOptions (GPT, 4 МиБ выравнивание, noatime).
func (d *Draft) Plan() []PartPlan {
	if d == nil || d.Valid() != nil {
		return nil
	}
	var out []PartPlan
	start := alignMiB
	for i, p := range d.Parts {
		pp := PartPlan{Num: i + 1, Role: p.Role, Label: d.Label(i), FS: p.FS, StartMiB: start, EndMiB: start + p.MiB, SizeBytes: p.MiB * mib}
		switch {
		case p.FS == "linux-swap":
			pp.Note = "⚠️ ускоряет износ флешки"
		case p.FS == "exfat":
			pp.Note = "exFAT: читается на Windows/macOS"
		case p.FS == "ntfs":
			pp.Note = "NTFS: для Windows, заметно грузит CPU роутера"
		case p.Role == RoleData:
			pp.Note = "ext4 без журнала, noatime"
		case d.ServiceJournal:
			pp.Journal, pp.Note = true, "ext4 с журналом, noatime"
		default:
			pp.Note = "ext4 без журнала, noatime"
		}
		out = append(out, pp)
		start += p.MiB
	}
	return out
}

// customPlan проверяет готовую таблицу под конкретный диск (размер мог измениться).
func customPlan(c []PartPlan, end uint64) []PartPlan {
	start := alignMiB
	out := make([]PartPlan, len(c))
	for i, p := range c {
		sz := p.SizeBytes / mib
		if sz == 0 || sz%alignMiB != 0 || p.Label == "" {
			return nil
		}
		p.Num, p.StartMiB, p.EndMiB = i+1, start, start+sz
		start += sz
		out[i] = p
	}
	if start > end {
		return nil
	}
	return out
}
