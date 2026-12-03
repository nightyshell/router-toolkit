// Package pkg: обёртка над opkg (Entware). Наборы пакетов ("профили")
// ставятся одной командой; места на UBIFS мало, поэтому тяжёлые пакеты
// помечены и по умолчанию предлагаются только при наличии USB-накопителя.
package pkg

import (
	"context"
	"io"
	"os/exec"
)

type Profile struct {
	ID, Help string
	Pkgs     []string
	Heavy    bool
}

// Размеры (Installed-Size) сверены с bin.entware.net/aarch64-k3.10/Packages 2026-12-03.
var Profiles = []Profile{
	{ID: "storage", Help: "разметка и форматирование USB (fdisk ~180К, e2fsprogs ~480К, blkid, lsblk)",
		Pkgs: []string{"fdisk", "e2fsprogs", "blkid", "lsblk"}},
	{ID: "storage-extra", Help: "SMART, hdparm, NTFS", Pkgs: []string{"smartmontools", "hdparm", "ntfs-3g"}},
	{ID: "tools", Help: "curl, ca-bundle, jq, socat", Pkgs: []string{"curl", "ca-bundle", "jq", "socat"}},
	{ID: "tunnel-cloudflared", Help: "Cloudflare Quick Tunnel (~25 МБ на aarch64, ~29 МБ на mipsel)",
		Pkgs: []string{"cloudflared"}, Heavy: true},
}

func run(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "opkg", args...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

func Update(ctx context.Context, out io.Writer) error { return run(ctx, out, "update") }
func Install(ctx context.Context, out io.Writer, p ...string) error {
	return run(ctx, out, append([]string{"install"}, p...)...)
}
func Remove(ctx context.Context, out io.Writer, p ...string) error {
	return run(ctx, out, append([]string{"remove"}, p...)...)
}
func Upgradable(ctx context.Context, out io.Writer) error {
	return run(ctx, out, "list-upgradable")
}
