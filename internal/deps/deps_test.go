package deps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type fake struct {
	calls   []string
	infos   map[string]string
	free    uint64
	failUpd bool
	onInst  func()
}

func (f *fake) Opkg(_ context.Context, _ io.Writer, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "update":
		if f.failUpd {
			return "", errors.New("нет сети")
		}
	case "info":
		return f.infos[args[1]], nil
	case "install":
		if f.onInst != nil {
			f.onInst()
		}
	}
	return "", nil
}
func (f *fake) FreeKB(string) (uint64, error) { return f.free, nil }

var infos = map[string]string{
	"parted":      "Package: parted\nVersion: 3.6-2\nDepends: libc, libssp, libparted, libreadline\nStatus: unknown ok not-installed\nSize: 40000\n",
	"libparted":   "Package: libparted\nDepends: libc, libuuid\nStatus: unknown ok not-installed\nSize: 100000\n",
	"libreadline": "Package: libreadline\nDepends: libc\nStatus: install ok installed\nSize: 70000\n",
	"libuuid":     "Package: libuuid\nStatus: unknown ok not-installed\nSize: 10000\n",
	"e2fsprogs":   "Package: e2fsprogs\nDepends: libc, libuuid, libext2fs\nStatus: unknown ok not-installed\nSize: 200000\n",
	"libext2fs":   "Package: libext2fs\nStatus: unknown ok not-installed\nSize: 50000\n",
}

func setup(t *testing.T, f *fake, have map[string]bool) {
	oldRun, oldLook := run, lookPath
	run = f
	lookPath = func(b string) (string, error) {
		if have[b] {
			return "/opt/bin/" + b, nil
		}
		return "", errors.New("нет")
	}
	t.Cleanup(func() { run, lookPath = oldRun, oldLook })
}

func TestMissingDedup(t *testing.T) {
	setup(t, &fake{}, map[string]bool{"blkid": true})
	needs, unk := ForBins("parted", "mkfs.ext4", "tune2fs", "blkid", "parted", "weird")
	if len(unk) != 1 || unk[0] != "weird" {
		t.Fatal(unk)
	}
	if got := strings.Join(Missing(needs...), ","); got != "parted,e2fsprogs,tune2fs" {
		t.Fatal(got)
	}
}

func TestEnsureInstalls(t *testing.T) {
	have := map[string]bool{}
	f := &fake{infos: infos, free: 20000, onInst: func() { have["parted"], have["mkfs.ext4"] = true, true }}
	setup(t, f, have)
	var out bytes.Buffer
	if err := EnsureBins(context.Background(), &out, "parted", "mkfs.ext4"); err != nil {
		t.Fatal(err, out.String())
	}
	if f.calls[0] != "update" || f.calls[len(f.calls)-1] != "install parted e2fsprogs" {
		t.Fatal(f.calls)
	}
	s := out.String()
	// parted 40000 + libparted 100000 + libuuid 10000 + e2fsprogs 200000 + libext2fs 50000 (libreadline уже стоит)
	if !strings.Contains(s, "Нужны пакеты: parted, e2fsprogs") || !strings.Contains(s, "скачать ≈ 391 КБ") ||
		!strings.Contains(s, "libparted") || strings.Contains(s, "libreadline") || !strings.Contains(s, "✅") {
		t.Fatal(s)
	}
}

func TestEnsureNothingMissing(t *testing.T) {
	f := &fake{}
	setup(t, f, map[string]bool{"parted": true})
	if err := EnsureBins(context.Background(), io.Discard, "parted"); err != nil || len(f.calls) != 0 {
		t.Fatal(err, f.calls)
	}
}

func TestEnsureNoSpace(t *testing.T) {
	f := &fake{infos: infos, free: 1000}
	setup(t, f, nil)
	err := EnsureBins(context.Background(), io.Discard, "parted")
	if err == nil || !strings.Contains(err.Error(), "мало места") {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "install") {
			t.Fatal("установка не должна начинаться при нехватке места")
		}
	}
}

func TestEnsureUpdateFailsAndNotInRepo(t *testing.T) {
	f := &fake{failUpd: true}
	setup(t, f, nil)
	if err := EnsureBins(context.Background(), io.Discard, "parted"); err == nil || !strings.Contains(err.Error(), "opkg install parted") {
		t.Fatal(err)
	}
	f2 := &fake{infos: map[string]string{"other": "Package: other\nSize: 1\n"}, free: 99999}
	setup(t, f2, nil)
	if err := EnsureBins(context.Background(), io.Discard, "parted"); err == nil || !strings.Contains(err.Error(), "нет в подключённых") {
		t.Fatal(err)
	}
}

func TestEnsureStillMissing(t *testing.T) {
	f := &fake{infos: infos, free: 20000}
	setup(t, f, nil)
	if err := EnsureBins(context.Background(), io.Discard, "parted"); err == nil || !strings.Contains(err.Error(), "по-прежнему") {
		t.Fatal(err)
	}
}

func TestParseInfo(t *testing.T) {
	pi := parseInfo("parted", infos["parted"])
	if !pi.Found || pi.Installed || pi.Size != 40000 || strings.Join(pi.Depends, ",") != "libparted,libreadline" {
		t.Fatalf("%+v", pi)
	}
	if !parseInfo("libreadline", infos["libreadline"]).Installed {
		t.Fatal("installed")
	}
}
