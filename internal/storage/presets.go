package storage

import "fmt"

// Готовые схемы мастера разметки (по назначению). Каждая даёт точную таблицу разделов для предпросмотра.
const (
	PresetAppsData       = "ad"  // APPS + DATA
	PresetAppsBackupData = "abd" // APPS + BACKUP + DATA
	PresetAppsSwapData   = "asd" // APPS + SWAP + DATA
	PresetSingleExt4     = "e4"  // один раздел ext4 (RTK: apps/ backup/ logs/)
	PresetSingleExfat    = "ex"  // один раздел exFAT (читается на Windows/macOS; Entware сюда ставить нельзя)
)

// Preset — схема для экрана выбора.
type Preset struct{ ID, Title, Hint string }

// Presets — порядок показа.
var Presets = []Preset{
	{PresetAppsData, "📦 Приложения + 📂 Данные", "APPS ext4 с журналом + DATA ext4 без журнала"},
	{PresetAppsBackupData, "📦 Приложения + 🛡 Бэкапы + 📂 Данные", "отдельный раздел под резервные копии Entware"},
	{PresetAppsSwapData, "📦 Приложения + ⚡ Swap + 📂 Данные", "подкачка 256–512 МиБ; ускоряет износ флешки"},
	{PresetSingleExt4, "1️⃣ Один раздел ext4", "RTK с каталогами apps/ backup/ logs/"},
	{PresetSingleExfat, "🪟 Один раздел exFAT", "для файлов с ПК; Entware и бэкапы сюда нельзя"},
}

// PresetByID — схема по коду.
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

func presetPlan(o PlanOptions, end uint64) []PartPlan {
	avail := end - alignMiB
	switch o.Preset {
	case PresetSingleExt4:
		o.Preset, o.SinglePart = "", true
		return Plan(o)
	case PresetSingleExfat:
		return []PartPlan{{Num: 1, Role: RoleShare, Label: roleLabel[RoleShare], FS: "exfat", StartMiB: alignMiB,
			SizeBytes: avail * mib, Note: "exFAT: без прав доступа и симлинков — только для файлов"}}
	case PresetAppsData, PresetAppsBackupData, PresetAppsSwapData:
	default:
		return nil
	}
	apps := o.AppsMiB
	if apps == 0 {
		switch {
		case avail <= 4000:
			apps = avail * 50 / 100
		case avail > 16000:
			apps = 2048
		default:
			apps = 1024
		}
	}
	var mid uint64
	role := ""
	switch o.Preset {
	case PresetAppsBackupData:
		role = RoleBackup
		mid = o.BackupMiB
		if mid == 0 {
			mid = max(512, o.OptUsedBytes*3/mib)
			if q := avail / 4; mid > q {
				mid = max(q, 256)
			}
		}
	case PresetAppsSwapData:
		role = RoleSwap
		mid = min(max(o.SwapMiB, 256), 512)
	}
	apps, mid = align4(apps), align4(mid)
	if role == "" {
		mid = 0
	}
	if apps < 256 || apps+mid+256 > avail { // DATA — не меньше 256 МиБ
		return nil
	}
	var out []PartPlan
	start := alignMiB
	add := func(r, fs string, journal bool, sz uint64, note string) {
		p := PartPlan{Num: len(out) + 1, Role: r, Label: roleLabel[r], FS: fs, Journal: journal, StartMiB: start, Note: note}
		if sz == 0 {
			p.EndMiB, p.SizeBytes = end, (end-start)*mib
		} else {
			p.EndMiB, p.SizeBytes = start+sz, sz*mib
			start += sz
		}
		out = append(out, p)
	}
	add(RoleApps, "ext4", true, apps, "ext4 с журналом, noatime")
	switch role {
	case RoleBackup:
		add(RoleBackup, "ext4", true, mid, "ext4 с журналом; НЕ шарить (токены/конфиги)")
	case RoleSwap:
		note := "⚠️ ускоряет износ флешки"
		if o.RAMMiB > 256 {
			note = fmt.Sprintf("⚠️ ускоряет износ флешки; при %d МБ ОЗУ обычно не нужен", o.RAMMiB)
		}
		add(RoleSwap, "linux-swap", false, mid, note)
	}
	add(RoleData, "ext4", false, 0, "ext4 без журнала, noatime")
	return out
}
