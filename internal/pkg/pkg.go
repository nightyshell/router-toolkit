// Package pkg: обёртка над opkg (Entware). Наборы пакетов ("профили")
// ставятся одной командой; места на UBIFS мало, поэтому тяжёлые пакеты
// помечены и по умолчанию предлагаются только при наличии USB-накопителя.
package pkg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

type Profile struct {
	ID, Help string
	Pkgs     []string
	Heavy    bool
}

// Размеры (Installed-Size) сверены с bin.entware.net/aarch64-k3.10/Packages 2026-12-03.
var Profiles = []Profile{
	{ID: "storage", Help: "разметка и форматирование USB (parted, fdisk ~180К, e2fsprogs ~480К, blkid, lsblk)",
		Pkgs: []string{"parted", "fdisk", "e2fsprogs", "tune2fs", "blkid", "lsblk"}},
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

// Pkg — запись opkg: «имя - версия - описание».
type Pkg struct{ Name, Version, Desc string }

// ParseList разбирает вывод `opkg find` / `opkg list-installed`.
func ParseList(out string) []Pkg {
	var res []Pkg
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		parts := strings.SplitN(l, " - ", 3)
		if len(parts) < 2 || strings.ContainsAny(parts[0], " \t") || parts[0] == "" {
			continue
		}
		p := Pkg{Name: parts[0], Version: strings.TrimSpace(parts[1])}
		if len(parts) == 3 {
			p.Desc = strings.TrimSpace(parts[2])
		}
		res = append(res, p)
	}
	return res
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)

// ValidName — допустимое имя пакета (защита от подстановки аргументов в opkg).
func ValidName(s string) bool { return nameRe.MatchString(s) }

func output(ctx context.Context, args ...string) (string, error) {
	var b bytes.Buffer
	cmd := exec.CommandContext(ctx, "opkg", args...)
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return b.String(), err
}

// Find ищет пакеты по части имени (глоб *q*). Не больше max результатов.
func Find(ctx context.Context, q string, max int) ([]Pkg, error) {
	if !ValidName(q) {
		return nil, errors.New("в названии допустимы латинские буквы, цифры и . _ + -")
	}
	out, err := output(ctx, "find", "*"+q+"*")
	list := ParseList(out)
	if err != nil && len(list) == 0 {
		return nil, fmt.Errorf("opkg find: %v", err)
	}
	if len(list) > max {
		list = list[:max]
	}
	return list, nil
}

// Installed — установленные пакеты; q != "" фильтрует по подстроке имени.
func Installed(ctx context.Context, q string) ([]Pkg, error) {
	out, err := output(ctx, "list-installed")
	list := ParseList(out)
	if err != nil && len(list) == 0 {
		return nil, fmt.Errorf("opkg list-installed: %v", err)
	}
	if q == "" {
		return list, nil
	}
	var res []Pkg
	q = strings.ToLower(q)
	for _, p := range list {
		if strings.Contains(strings.ToLower(p.Name), q) {
			res = append(res, p)
		}
	}
	return res, nil
}

// UpgradeAll — opkg update, затем opkg upgrade.
func UpgradeAll(ctx context.Context, out io.Writer) error {
	if err := Update(ctx, out); err != nil {
		return err
	}
	return run(ctx, out, "upgrade")
}

// App — «популярное приложение» каталога бота (список назвал владелец). Имена пакетов — предположение по
// названию проекта, описания не добавлены намеренно: перед установкой бот ищет пакет через opkg find и
// честно говорит, если в подключённых репозиториях его нет.
type App struct{ Name, Pkg, Desc, Note string }

var Popular = []App{
	{Name: "z2k", Pkg: "z2k"},
	{Name: "nfqws2", Pkg: "nfqws2"},
	{Name: "AWG Manager", Pkg: "awg-manager"},
	{Name: "MagiTrickle", Pkg: "magitrickle"},
	{Name: "firc", Pkg: "firc"},
}
