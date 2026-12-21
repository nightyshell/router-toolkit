package appcat

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// CloudflaredLink — где rtk ищет cloudflared (относительно root).
const CloudflaredLink = "opt/bin/cloudflared"

// InstallCloudflared ставит cloudflared. С USB — бинарник распаковывается из пакета прямо на USB
// (<usb>/rtk-apps/cloudflared/opt/bin/cloudflared, .ipk качается в ОЗУ), в /opt — только симлинк:
// встроенная память не нужна вовсе. Без USB — обычный opkg install (временные файлы в ОЗУ).
func InstallCloudflared(ctx context.Context, root, usb string, out io.Writer) error {
	link := filepath.Join(root, CloudflaredLink)
	if dangling(link) {
		os.Remove(link) // ссылка на пропавший USB
	}
	if usb == "" {
		step(ctx, out, "opkg install cloudflared (во встроенную память)")
		return opkgRAM(ctx, 10*time.Minute, out, "install", "cloudflared")
	}
	dest := filepath.Join(usb, "rtk-apps/cloudflared")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(OpkgTmp, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(OpkgTmp)
	step(ctx, out, "загрузка пакета cloudflared в ОЗУ и распаковка на USB (%s)", usb)
	// пути вшиты в скрипт (без $1: /bin/sh Keenetic теряет аргументы после -c)
	sh := `set -e; cd ` + shellQuote(OpkgTmp) + `
opkg update >/dev/null 2>&1 || true
opkg download cloudflared
ipk=$(ls cloudflared_*.ipk | head -n 1)
tar -xzf "$ipk" ./data.tar.gz
tar -xzf data.tar.gz -C ` + shellQuote(dest) + ` ./opt/bin/cloudflared
chmod 755 ` + shellQuote(filepath.Join(dest, CloudflaredLink))
	if err := RunOp(ctx, 10*time.Minute, out, z2kShell(root), "-c", sh); err != nil {
		return fmt.Errorf("загрузка cloudflared на USB: %w", err)
	}
	bin := filepath.Join(dest, CloudflaredLink)
	if fi, err := os.Stat(bin); err != nil || fi.IsDir() {
		return fmt.Errorf("после распаковки нет %s", bin)
	}
	os.MkdirAll(filepath.Dir(link), 0o755)
	os.Remove(link)
	if err := os.Symlink(bin, link); err != nil {
		return err
	}
	EnsureExec(ctx, usb, out)
	if err := InstallMountHook(root, usb, nil); err != nil {
		fmt.Fprintf(out, "⚠️ хук ожидания USB не записан: %v\n", err)
	}
	fmt.Fprintf(out, "▶ cloudflared на USB (%s), во встроенной памяти — только ссылка\n", usb)
	return nil
}

// RemoveCloudflared удаляет cloudflared: ссылку и копию на USB, либо пакет opkg.
func RemoveCloudflared(ctx context.Context, root string, out io.Writer) error {
	link := filepath.Join(root, CloudflaredLink)
	if t, err := os.Readlink(link); err == nil {
		step(ctx, out, "удаление cloudflared с USB")
		os.Remove(link)
		// <usb>/rtk-apps/cloudflared/opt/bin/cloudflared → <usb>/rtk-apps/cloudflared
		d := filepath.Dir(filepath.Dir(filepath.Dir(t)))
		if filepath.Base(d) == "cloudflared" && filepath.Base(filepath.Dir(d)) == "rtk-apps" {
			return os.RemoveAll(d)
		}
		return nil
	}
	step(ctx, out, "opkg remove cloudflared")
	return RunOp(ctx, 2*time.Minute, out, "opkg", "remove", "cloudflared")
}
