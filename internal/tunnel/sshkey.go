package tunnel

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
)

// EnsureSSHKey создаёт постоянный ed25519-ключ для SSH-туннелей, у которых адрес зависит от ключа (srv.us).
// OpenSSH на Entware идёт без ssh-keygen (а ssh-keygen из dropbear делает ключ другого формата), поэтому
// файл в формате openssh-key-v1 пишем сами. Ключ без пароля, права 600; существующий не трогается.
func EnsureSSHKey(path string) error {
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	b := marshalOpenSSHEd25519(pub, priv, "rtk")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(path+".pub", authorizedKey(pub), 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func sshString(b []byte) []byte {
	out := make([]byte, 4, 4+len(b))
	binary.BigEndian.PutUint32(out, uint32(len(b)))
	return append(out, b...)
}

func pubBlob(pub ed25519.PublicKey) []byte {
	return append(sshString([]byte("ssh-ed25519")), sshString(pub)...)
}

func authorizedKey(pub ed25519.PublicKey) []byte {
	return []byte(fmt.Sprintf("ssh-ed25519 %s rtk\n", b64(pubBlob(pub))))
}

func marshalOpenSSHEd25519(pub ed25519.PublicKey, priv ed25519.PrivateKey, comment string) []byte {
	var chk [4]byte
	rand.Read(chk[:])
	var inner []byte
	inner = append(inner, chk[:]...)
	inner = append(inner, chk[:]...)
	inner = append(inner, sshString([]byte("ssh-ed25519"))...)
	inner = append(inner, sshString(pub)...)
	inner = append(inner, sshString(priv)...) // seed||pub, 64 байта
	inner = append(inner, sshString([]byte(comment))...)
	for i := byte(1); len(inner)%8 != 0; i++ {
		inner = append(inner, i)
	}
	var out []byte
	out = append(out, []byte("openssh-key-v1\x00")...)
	out = append(out, sshString([]byte("none"))...)
	out = append(out, sshString([]byte("none"))...)
	out = append(out, sshString(nil)...)
	out = append(out, 0, 0, 0, 1)
	out = append(out, sshString(pubBlob(pub))...)
	out = append(out, sshString(inner)...)
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: out})
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
