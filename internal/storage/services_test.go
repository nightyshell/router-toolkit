package storage

import "testing"

func TestResolveServicesPrefersBuiltin(t *testing.T) {
	opts := ResolveServices([]string{"tsmb", "dlna"})
	byID := map[string]ServiceOption{}
	for _, o := range opts {
		byID[o.Spec.ID] = o
	}
	if !byID["smb"].UseBuiltin || byID["smb"].MatchedCmp != "tsmb" {
		t.Fatalf("smb should use builtin tsmb: %+v", byID["smb"])
	}
	if !byID["dlna"].UseBuiltin {
		t.Fatalf("dlna should use builtin: %+v", byID["dlna"])
	}
	if byID["torrent"].UseBuiltin || byID["torrent"].Spec.EntwarePkg == "" {
		t.Fatalf("torrent should fallback to Entware: %+v", byID["torrent"])
	}
}

func TestCanSharePartitionForbidsBackupAndApps(t *testing.T) {
	for _, bad := range [][2]string{{RoleBackup, "BACKUP"}, {"", "RTKBACK"}, {RoleApps, "APPS"}, {RoleSingle, "RTK"}} {
		if err := CanSharePartition(bad[0], bad[1]); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
	for _, ok := range [][2]string{{RoleShare, "SHARE"}, {RoleData, "DATA"}} {
		if err := CanSharePartition(ok[0], ok[1]); err != nil {
			t.Errorf("unexpected error for %v: %v", ok, err)
		}
	}
}
