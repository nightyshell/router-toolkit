package storage

import "testing"

func TestPlanLayout(t *testing.T) {
	cases := []struct {
		size  uint64
		roles []string
	}{
		{256 * 1000 * 1000, []string{RoleUtil}},
		{512 * 1000 * 1000, []string{RoleUtil}},
		{1 * 1000 * 1000 * 1000, []string{RoleUtil, RoleBackup}},
		{2 * 1000 * 1000 * 1000, []string{RoleUtil, RoleBackup}},
		{4 * 1000 * 1000 * 1000, []string{RoleUtil, RoleData, RoleBackup}},
		{16 * 1000 * 1000 * 1000, []string{RoleUtil, RoleData, RoleBackup}},
		{64 * 1000 * 1000 * 1000, []string{RoleUtil, RoleData, RoleMedia, RoleBackup}},
	}
	for _, c := range cases {
		p := PlanLayout(c.size)
		if len(p) != len(c.roles) {
			t.Fatalf("%d: %d parts, want %d", c.size, len(p), len(c.roles))
		}
		prev := uint64(1)
		var sum uint64
		for i, pp := range p {
			if pp.Role != c.roles[i] || pp.StartMiB != prev || pp.Label != RoleLabel(pp.Role) {
				t.Errorf("%d part %d: %+v", c.size, i, pp)
			}
			if pp.EndMiB != 0 {
				prev = pp.EndMiB
			}
			sum += pp.SizeBytes
			if pp.SizeBytes < 64*mib {
				t.Errorf("%d part %d too small: %d", c.size, i, pp.SizeBytes)
			}
		}
		if sum > c.size {
			t.Errorf("%d: sum %d exceeds disk", c.size, sum)
		}
	}
	if PlanLayout(5*mib) != nil {
		t.Error("tiny disk should have no plan")
	}
}

func TestDiskGuardRejects(t *testing.T) {
	for _, n := range []string{"mtd0", "ubi0", "mmcblk0", "sda1", "/dev/loop0", ""} {
		if _, err := DiskGuard(n); err == nil {
			t.Errorf("%q must be rejected", n)
		}
	}
}

func TestPrepareSteps(t *testing.T) {
	p := PlanLayout(8 * 1000 * 1000 * 1000)
	s := PrepareSteps("sda", p, true)
	if s[0][3] != "mklabel" || s[len(s)-1][0] != "mkfs.ext4" {
		t.Fatalf("%v", s)
	}
}
