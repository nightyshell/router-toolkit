package storage

import "testing"

func TestAdviseDestructiveOnlyWhenNeeded(t *testing.T) {
	p := &PartInfo{Dev: "/dev/sda1", Disk: "sda", StartSect: 2048, SB: &Superblock{Compat: compatHasJournal, Errors: ErrorsRemountRO, State: 1}}
	p.Findings = analyze(p)
	for _, o := range Advise(p, nil) {
		if o.Destructive {
			t.Fatalf("для здоровой ФС предложено разрушительное действие %s", o.ID)
		}
	}
	bad := &PartInfo{Dev: "/dev/sda1", Disk: "sda", StartSect: 63, SB: &Superblock{Incompat: incompat64bit, State: 2, ErrorCount: 3}}
	bad.Findings = analyze(bad)
	ids := map[string]Option{}
	for _, o := range Advise(bad, nil) {
		ids[o.ID] = o
	}
	if _, ok := ids["fsck"]; !ok {
		t.Fatal("нет варианта fsck при ошибках ФС")
	}
	if o, ok := ids["reformat_nj"]; !ok || !o.Destructive {
		t.Fatal("нет разрушительного варианта переформатирования для невыровненного раздела")
	}
}
