// Package warp: бесплатный туннель Cloudflare WARP как последний вариант
// для доступа к Telegram. Регистрацию делает внешний wgcf (ViRb3/wgcf):
// API Cloudflare проверяет TLS-отпечаток клиента, wgcf для этого использует uTLS,
// поэтому повторять регистрацию на stdlib Go ненадёжно и раздувает бинарник.
// wgcf скачивается по требованию во временный каталог, после генерации
// профиля удаляется (экономия места). Профиль импортируется в штатный
// WireGuard KeeneticOS (компонент "WireGuard VPN") — см. Apply.
package warp

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const WgcfVersion = "2.3.1" // последний релиз на 2026-12-03

// wgcfAsset: имя файла релиза под текущую архитектуру (список ассетов проверен в GitHub API).
func wgcfAsset() (string, error) {
	switch runtime.GOARCH {
	case "arm64":
		return "linux_arm64", nil
	case "mipsle":
		return "linux_mipsle_softfloat", nil
	case "mips":
		return "linux_mips_softfloat", nil
	case "arm":
		return "linux_armv7", nil
	case "amd64":
		return "linux_amd64", nil
	}
	return "", fmt.Errorf("нет сборки wgcf для %s", runtime.GOARCH)
}

type Profile struct {
	PrivateKey, Address4, Address6, PeerPublicKey, Endpoint string
	MTU                                                     string
}

// Register скачивает wgcf, регистрирует устройство и генерирует профиль в dir.
// hc должен ходить по рабочему маршруту (может понадобиться для GitHub).
func Register(ctx context.Context, hc *http.Client, dir string, out io.Writer) (*Profile, error) {
	asset, err := wgcfAsset()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	bin := filepath.Join(os.TempDir(), "wgcf")
	url := fmt.Sprintf("https://github.com/ViRb3/wgcf/releases/download/v%s/wgcf_%s_%s", WgcfVersion, WgcfVersion, asset)
	fmt.Fprintf(out, "скачиваю %s\n", url)
	if err := download(ctx, hc, url, bin); err != nil {
		return nil, err
	}
	defer os.Remove(bin)
	// TODO: сверять SHA256 с checksums из релиза.
	for _, args := range [][]string{{"register", "--accept-tos"}, {"generate"}} {
		if _, err := os.Stat(filepath.Join(dir, "wgcf-account.toml")); err == nil && args[0] == "register" {
			continue
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, out, out
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("wgcf %s: %w", args[0], err)
		}
	}
	return ParseProfile(filepath.Join(dir, "wgcf-profile.conf"))
}

func download(ctx context.Context, hc *http.Client, url, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download: %s", resp.Status)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 30<<20)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func ParseProfile(path string) (*Profile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	p := &Profile{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "PrivateKey":
			p.PrivateKey = v
		case "PublicKey":
			p.PeerPublicKey = v
		case "Endpoint":
			p.Endpoint = v
		case "MTU":
			p.MTU = v
		case "Address":
			for _, a := range strings.Split(v, ",") {
				a = strings.TrimSpace(a)
				if strings.Contains(a, ":") {
					p.Address6 = a
				} else {
					p.Address4 = a
				}
			}
		}
	}
	return p, sc.Err()
}

// Apply: создание интерфейса WireGuard в KeeneticOS.
// НЕ РЕАЛИЗОВАНО НАМЕРЕННО до проверки на устройстве: точный набор команд
// RCI/ndmc для WireGuard-интерфейса нужно снять с живого роутера
// (например, `show running-config` после ручного импорта .conf в веб-интерфейсе).
// Пока модуль сохраняет профиль, который импортируется вручную
// (Интернет → Другие подключения → WireGuard → Загрузить из файла)
// или через awg-manager, если он установлен.
func Apply(p *Profile) error {
	return fmt.Errorf("автоимпорт WARP в NDMS ещё не реализован: импортируйте wgcf-profile.conf вручную")
}
