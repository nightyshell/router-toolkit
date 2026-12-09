package tunnel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureSSHKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	if err := EnsureSSHKey(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "-----BEGIN OPENSSH PRIVATE KEY-----") {
		t.Fatal("не openssh-формат")
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatal("права", st.Mode())
	}
	before := string(b)
	if err := EnsureSSHKey(p); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(p)
	if string(b2) != before {
		t.Fatal("существующий ключ перезаписан")
	}
	// если на машине есть настоящий ssh-keygen — он должен принять ключ и дать тот же публичный
	if kg, err := exec.LookPath("ssh-keygen"); err == nil {
		out, err := exec.Command(kg, "-y", "-f", p).Output()
		if err != nil {
			t.Fatalf("ssh-keygen не принял ключ: %v", err)
		}
		pub, _ := os.ReadFile(p + ".pub")
		if strings.Fields(string(out))[1] != strings.Fields(string(pub))[1] {
			t.Fatal("публичные ключи различаются")
		}
	}
}
