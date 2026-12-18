package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func mkroot(t *testing.T) string {
	r := t.TempDir()
	for _, f := range []string{"etc/rtk.conf", "bin/app", "var/run/x.pid", "tmp/y", "var/log/z.log", "swapfile"} {
		p := filepath.Join(r, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("data-"+f), 0o644)
	}
	os.Symlink("app", filepath.Join(r, "bin/link"))
	return r
}

func names(t *testing.T, arc string) map[string]bool {
	f, _ := os.Open(arc)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	m := map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		m[h.Name] = true
	}
	return m
}

func TestCreateExcludesAndPerms(t *testing.T) {
	root := mkroot(t)
	dest := t.TempDir()
	arc, man, err := Create(context.Background(), Options{Root: root, DestDir: dest, AllowSame: true, Version: "vtest", Packages: []string{"a - 1"}})
	if err != nil {
		t.Fatal(err)
	}
	n := names(t, arc)
	for _, want := range []string{"etc/rtk.conf", "bin/app", "bin/link", ManifestIn} {
		if !n[want] {
			t.Errorf("missing %s in %v", want, n)
		}
	}
	for _, bad := range []string{"var/run/x.pid", "tmp/y", "var/log/z.log", "swapfile"} {
		if n[bad] {
			t.Errorf("%s should be excluded", bad)
		}
	}
	st, _ := os.Stat(arc)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("perm %o", st.Mode().Perm())
	}
	if man.Files == 0 {
		t.Error("no files counted")
	}
	m, err := ReadManifest(arc)
	if err != nil || m.RTKVersion != "vtest" {
		t.Fatalf("manifest: %v %+v", err, m)
	}
	out := t.TempDir()
	if _, err := Extract(arc, out, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "etc/rtk.conf")); string(b) != "data-etc/rtk.conf" {
		t.Errorf("restore mismatch: %q", b)
	}
	if l, _ := os.Readlink(filepath.Join(out, "bin/link")); l != "app" {
		t.Errorf("symlink lost")
	}
}

func TestListRetainDelete(t *testing.T) {
	root := mkroot(t)
	dest := t.TempDir()
	for i := 0; i < 4; i++ {
		if _, _, err := Create(context.Background(), Options{Root: root, DestDir: dest, AllowSame: true}); err != nil {
			t.Fatal(err)
		}
	}
	if len(List(dest)) != 4 {
		t.Fatalf("list %d", len(List(dest)))
	}
	if r := Retain(dest, 2); len(r) != 2 || len(List(dest)) != 2 {
		t.Errorf("retain: %v", r)
	}
	if err := Delete(dest, "../x"); err == nil {
		t.Error("path traversal accepted")
	}
}

func TestExtractRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	arc := filepath.Join(dir, "bad.tar.gz")
	f, _ := os.Create(arc)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "../evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	f.Close()
	if _, err := Extract(arc, filepath.Join(dir, "out"), nil); err == nil {
		t.Error("traversal not rejected")
	}
}

func TestSplit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a")
	os.WriteFile(p, make([]byte, 2500), 0o600)
	parts, err := Split(p, 1000)
	if err != nil || len(parts) != 3 {
		t.Fatalf("%v %v", parts, err)
	}
}
