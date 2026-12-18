package storage

import (
	"strings"
	"testing"
)

func TestPlanPurposeBased(t *testing.T) {
	const gb = uint64(1000 * 1000 * 1000)

	// < 1 GB → 1 partition RTK (ext4, journal, apps/backup/logs)
	p := Plan(PlanOptions{DiskBytes: 512 * 1000 * 1000})
	if len(p) != 1 || p[0].Label != "RTK" || !p[0].Journal || p[0].StartMiB != 4 || len(p[0].Dirs) != 3 {
		t.Fatalf("<1GB: %+v", p)
	}

	// 1-4 GB → APPS (~70%, journal) + DATA (no journal)
	p = Plan(PlanOptions{DiskBytes: 2 * gb})
	if len(p) != 2 || p[0].Label != "APPS" || !p[0].Journal || p[1].Label != "DATA" || p[1].Journal {
		t.Fatalf("2GB: %+v", p)
	}
	if p[0].StartMiB%4 != 0 || p[0].EndMiB%4 != 0 || p[1].StartMiB%4 != 0 {
		t.Fatalf("alignment: %+v", p)
	}

	// > 4 GB → APPS + BACKUP (max(512, 3x optUsed)) + DATA
	p = Plan(PlanOptions{DiskBytes: 32 * gb, OptUsedBytes: 300 << 20})
	if len(p) != 3 || p[0].Label != "APPS" || p[1].Label != "BACKUP" || p[2].Label != "DATA" {
		t.Fatalf("32GB: %+v", p)
	}
	// 3 * 300 MiB = 900 MiB
	if backMiB := p[1].SizeBytes >> 20; backMiB < 896 || backMiB > 904 {
		t.Fatalf("BACKUP size expected ~900 MiB, got %d MiB", backMiB)
	}

	// Optional SWAP only when RAM <= 256 MB
	pSwapOK := Plan(PlanOptions{DiskBytes: 32 * gb, RAMMiB: 128, WantSwap: true, SwapMiB: 384})
	if len(pSwapOK) != 4 || pSwapOK[2].Role != RoleSwap || pSwapOK[2].FS != "linux-swap" {
		t.Fatalf("SWAP on 128MB: %+v", pSwapOK)
	}
	pSwapDenied := Plan(PlanOptions{DiskBytes: 32 * gb, RAMMiB: 512, WantSwap: true})
	if len(pSwapDenied) != 3 {
		t.Fatalf("SWAP should be ignored on 512MB: %+v", pSwapDenied)
	}

	// Optional SHARE (exFAT) on big drive
	pShare := Plan(PlanOptions{DiskBytes: 64 * gb, WantShare: true, ShareFS: "exfat"})
	if len(pShare) != 4 || pShare[2].Role != RoleShare || pShare[2].FS != "exfat" || pShare[2].Label != "SHARE" {
		t.Fatalf("SHARE exfat: %+v", pShare)
	}

	// User chooses single partition on big drive
	pOne := Plan(PlanOptions{DiskBytes: 32 * gb, SinglePart: true})
	if len(pOne) != 1 || pOne[0].Label != "RTK" {
		t.Fatalf("SinglePart: %+v", pOne)
	}
}

func TestPrepareStepsExfatAndSwap(t *testing.T) {
	p := Plan(PlanOptions{DiskBytes: 32 * 1000 * 1000 * 1000, RAMMiB: 256, WantSwap: true, WantShare: true, ShareFS: "exfat"})
	steps := PrepareSteps("sda", p, true)
	var flat []string
	for _, s := range steps {
		flat = append(flat, strings.Join(s, " "))
	}
	all := strings.Join(flat, "\n")
	for _, want := range []string{"mklabel gpt", "mkfs.ext4", "mkswap -L SWAP", "mkfs.exfat -L SHARE", "blockdev --rereadpt /dev/sda"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}
