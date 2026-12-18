// Package backup: резервные копии Entware (/opt) в tar.gz с манифестом.
//
// Подход (изучен по описанию Flashkeen, код не копировался): Flashkeen сам архивы не делает, а вызывает
// KeenSnap/KeenKit и умеет управлять их архивами (в т.ч. зашифрованными .7z). rtk делает копию сам,
// стандартным tar.gz без внешних пакетов, и хранит её на отдельном разделе (по умолчанию роль «backup»,
// метка RTKBACK), но никогда на том же устройстве, где находится /opt.
//
// Согласованность: службы не останавливаются (остановка уронила бы бота, SSH и туннели). tar читает файлы
// по одному; если файл изменился во время чтения, tar предупреждает — такое предупреждение не считается ошибкой.
// Копии содержат rtk.conf, токены и пароли приложений: файлы создаются с правами 0600, каталог — 0700.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	Prefix     = "rtk-opt-"
	Suffix     = ".tar.gz"
	ManifestIn = ".rtk-backup-manifest.json"
	SubDir     = "rtk-backup" // каталог на разделе назначения
)

// Manifest — описание копии (кладётся внутрь архива и рядом с ним как <имя>.json).
type Manifest struct {
	RTKVersion string    `json:"rtk_version"`
	Arch       string    `json:"arch"`
	Created    time.Time `json:"created"`
	Source     string    `json:"source"`
	Bytes      int64     `json:"source_bytes"`
	Files      int       `json:"files"`
	WithLogs   bool      `json:"with_logs"`
	Packages   []string  `json:"opkg_installed"`
	Warnings   []string  `json:"warnings,omitempty"`
	Note       string    `json:"note"`
}

// Options — параметры создания копии.
type Options struct {
	Root      string // что копировать, обычно /opt
	DestDir   string // каталог для архивов (уже на нужном разделе)
	Version   string
	Arch      string
	WithLogs  bool
	Packages  []string
	Now       time.Time
	ExtraExcl []string // абсолютные пути, которые не копировать (например, сам каталог назначения)
	AllowSame bool     // только для тестов: разрешить то же устройство
}

// Entry — копия в списке.
type Entry struct {
	Name     string
	Path     string
	Size     int64
	Created  time.Time
	Manifest *Manifest
}

func excluded(rel string, withLogs bool) bool {
	rel = strings.TrimPrefix(rel, "./")
	switch {
	case rel == "var/run" || strings.HasPrefix(rel, "var/run/"):
		return true
	case rel == "tmp" || strings.HasPrefix(rel, "tmp/"):
		return true
	case rel == "var/lock" || strings.HasPrefix(rel, "var/lock/"):
		return true
	case !withLogs && (rel == "var/log" || strings.HasPrefix(rel, "var/log/")):
		return true
	}
	base := path.Base(rel)
	if base == "swapfile" || base == "swap.img" || strings.HasSuffix(base, ".swap") || strings.HasPrefix(base, "swapfile.") {
		return true
	}
	return false
}

func devOf(p string) uint64 {
	var st syscall.Stat_t
	if syscall.Stat(p, &st) != nil {
		return 0
	}
	return uint64(st.Dev)
}

// SameDevice — лежат ли два пути на одном устройстве (файловой системе).
func SameDevice(a, b string) bool {
	da, db := devOf(a), devOf(b)
	return da != 0 && da == db
}

// EstimateSize — размер того, что попадёт в копию, и нужное место (сжатие ~50 % + запас 8 МиБ; для проверки места
// берём несжатый размер: худший случай).
func EstimateSize(root string, withLogs bool) (uint64, int) {
	var total uint64
	n := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if rel != "." && excluded(filepath.ToSlash(rel), withLogs) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += uint64(info.Size())
				n++
			}
		}
		return nil
	})
	return total, n
}

// FreeBytes — доступно обычному пользователю (root) на файловой системе пути.
func FreeBytes(p string) uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(p, &st) != nil {
		return 0
	}
	return uint64(st.Bavail) * uint64(st.Bsize)
}

// Create создаёт копию. Возвращает путь к архиву.
func Create(ctx context.Context, o Options) (string, *Manifest, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if _, err := os.Stat(o.Root); err != nil {
		return "", nil, err
	}
	if !o.AllowSame && SameDevice(o.Root, nearestExisting(o.DestDir)) {
		return "", nil, errors.New("копию нельзя хранить на том же устройстве, где находится /opt — выберите раздел на USB-накопителе")
	}
	need, _ := EstimateSize(o.Root, o.WithLogs)
	if err := os.MkdirAll(o.DestDir, 0o700); err != nil {
		return "", nil, err
	}
	os.Chmod(o.DestDir, 0o700)
	if free := FreeBytes(o.DestDir); free < need+8<<20 {
		return "", nil, fmt.Errorf("мало места: копия может занять до %s, свободно %s", human(need), human(free))
	}
	name := Prefix + o.Now.Format("20060102-150405") + Suffix
	final := filepath.Join(o.DestDir, name)
	for i := 2; exists(final); i++ { // две копии в одну секунду
		final = filepath.Join(o.DestDir, Prefix+o.Now.Format("20060102-150405")+"-"+itoa(i)+Suffix)
	}
	tmp := final + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", nil, err
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(tmp)
		}
	}()
	gz, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	man := &Manifest{RTKVersion: o.Version, Arch: o.Arch, Created: o.Now, Source: o.Root, WithLogs: o.WithLogs, Packages: o.Packages,
		Note: "Резервная копия Entware. Содержит настройки rtk, токен бота и пароли приложений — храните в тайне."}
	excl := map[string]bool{}
	for _, e := range o.ExtraExcl {
		if r, err := filepath.EvalSymlinks(e); err == nil {
			e = r
		}
		excl[filepath.Clean(e)] = true
	}
	rootReal, _ := filepath.EvalSymlinks(o.Root)
	destReal, _ := filepath.EvalSymlinks(o.DestDir)
	err = filepath.WalkDir(o.Root, func(p string, d fs.DirEntry, werr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if werr != nil {
			man.Warnings = append(man.Warnings, "не прочитано: "+p)
			return nil
		}
		rel, _ := filepath.Rel(o.Root, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if excluded(rel, o.WithLogs) || excl[filepath.Clean(p)] || (destReal != "" && strings.HasPrefix(p+"/", destReal+"/")) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			man.Warnings = append(man.Warnings, "исчез во время копирования: "+rel)
			return nil
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, _ = os.Readlink(p)
		}
		if !info.Mode().IsRegular() && !info.IsDir() && link == "" && info.Mode()&(os.ModeSocket|os.ModeNamedPipe) != 0 {
			return nil // сокеты и каналы не нужны
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return nil
		}
		hdr.Name = rel
		if info.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		man.Files++
		if info.Mode().IsRegular() {
			in, err := os.Open(p)
			if err != nil {
				man.Warnings = append(man.Warnings, "не открыт: "+rel)
				// заголовок уже записан — дополняем нулями, чтобы архив остался целым
				_, err = io.CopyN(tw, zeroReader{}, hdr.Size)
				return err
			}
			n, err := io.CopyN(tw, in, hdr.Size)
			in.Close()
			if n < hdr.Size {
				io.CopyN(tw, zeroReader{}, hdr.Size-n)
				man.Warnings = append(man.Warnings, "уменьшился во время копирования: "+rel)
			}
			man.Bytes += hdr.Size
			_ = err
		}
		return nil
	})
	_ = rootReal
	if err != nil {
		return "", nil, err
	}
	mb, _ := json.MarshalIndent(man, "", "  ")
	if err := tw.WriteHeader(&tar.Header{Name: ManifestIn, Mode: 0o600, Size: int64(len(mb)), ModTime: o.Now, Typeflag: tar.TypeReg}); err != nil {
		return "", nil, err
	}
	if _, err := tw.Write(mb); err != nil {
		return "", nil, err
	}
	if err := tw.Close(); err != nil {
		return "", nil, err
	}
	if err := gz.Close(); err != nil {
		return "", nil, err
	}
	if err := f.Sync(); err != nil {
		return "", nil, err
	}
	f.Close()
	if err := os.Rename(tmp, final); err != nil {
		return "", nil, err
	}
	os.Chmod(final, 0o600)
	os.WriteFile(final+".json", mb, 0o600)
	ok = true
	return final, man, nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func nearestExisting(p string) string {
	for p != "" && p != "/" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		p = filepath.Dir(p)
	}
	return "/"
}

func human(b uint64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(u), 0
	for n := b / u; n >= u; n /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// List — копии в каталоге, новые первыми.
func List(dir string) []Entry {
	ents, _ := os.ReadDir(dir)
	var out []Entry
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, Prefix) || !strings.HasSuffix(n, Suffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		en := Entry{Name: n, Path: filepath.Join(dir, n), Size: info.Size(), Created: info.ModTime()}
		if b, err := os.ReadFile(filepath.Join(dir, n+".json")); err == nil {
			var m Manifest
			if json.Unmarshal(b, &m) == nil {
				en.Manifest = &m
				en.Created = m.Created
			}
		}
		out = append(out, en)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

// ValidName — имя копии без путей.
func ValidName(n string) bool {
	return strings.HasPrefix(n, Prefix) && strings.HasSuffix(n, Suffix) && !strings.ContainsAny(n, "/\\") && !strings.Contains(n, "..")
}

// Delete удаляет копию и её манифест.
func Delete(dir, name string) error {
	if !ValidName(name) {
		return errors.New("недопустимое имя копии")
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		return err
	}
	os.Remove(filepath.Join(dir, name+".json"))
	return nil
}

// Retain оставляет keep последних копий (keep <= 0 — ничего не удалять).
func Retain(dir string, keep int) []string {
	if keep <= 0 {
		return nil
	}
	list := List(dir)
	var removed []string
	for i := keep; i < len(list); i++ {
		if Delete(dir, list[i].Name) == nil {
			removed = append(removed, list[i].Name)
		}
	}
	return removed
}

// ReadManifest читает манифест из архива и проверяет, что архив читается целиком.
func ReadManifest(archive string) (*Manifest, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("архив повреждён: %w", err)
	}
	tr := tar.NewReader(gz)
	var man *Manifest
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return man, fmt.Errorf("архив повреждён: %w", err)
		}
		if h.Name == ManifestIn {
			var m Manifest
			if json.NewDecoder(tr).Decode(&m) == nil {
				man = &m
			}
		}
	}
	if man == nil {
		return nil, errors.New("в архиве нет манифеста rtk — это не копия rtk")
	}
	return man, nil
}

// safeName проверяет путь внутри архива: без абсолютных путей и «..», только внутри целевого каталога.
func safeName(n string) (string, bool) {
	n = path.Clean(strings.TrimPrefix(n, "./"))
	if n == "." {
		return "", false
	}
	if path.IsAbs(n) || n == ".." || strings.HasPrefix(n, "../") {
		return "", false
	}
	return n, true
}

// Extract распаковывает копию в каталог dst (создаётся). Пути наружу dst отвергаются.
// skip — относительные пути (и их содержимое), которые не трогать (например, var/run — там pid работающего rtk).
func Extract(archive, dst string, skip []string) (int, error) {
	f, err := os.Open(archive)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return 0, err
	}
	tr := tar.NewReader(gz)
	count := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, fmt.Errorf("архив повреждён: %w", err)
		}
		if h.Name == ManifestIn {
			continue
		}
		rel, ok := safeName(h.Name)
		if !ok {
			return count, fmt.Errorf("недопустимый путь в архиве: %q", h.Name)
		}
		skipped := false
		for _, s := range skip {
			if rel == s || strings.HasPrefix(rel, s+"/") {
				skipped = true
			}
		}
		if skipped {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(h.Mode)|0o700); err != nil {
				return count, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return count, err
			}
			os.Remove(target)
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(h.Mode)&0o7777)
			if err != nil {
				return count, err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			if err != nil {
				return count, err
			}
		case tar.TypeSymlink:
			os.MkdirAll(filepath.Dir(target), 0o755)
			os.Remove(target)
			if err := os.Symlink(h.Linkname, target); err != nil {
				return count, err
			}
		case tar.TypeLink:
			ln, ok := safeName(h.Linkname)
			if !ok {
				return count, fmt.Errorf("недопустимая жёсткая ссылка: %q", h.Linkname)
			}
			os.Remove(target)
			os.Link(filepath.Join(dst, filepath.FromSlash(ln)), target)
		default:
			continue
		}
		count++
	}
	return count, nil
}

// Split режет файл на части не больше part байт: <имя>.part01, .part02 … Возвращает пути частей.
func Split(file string, part int64) ([]string, error) {
	in, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	var out []string
	for i := 1; ; i++ {
		p := fmt.Sprintf("%s.part%02d", file, i)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return out, err
		}
		n, err := io.CopyN(f, in, part)
		f.Close()
		if n == 0 {
			os.Remove(p)
			break
		}
		out = append(out, p)
		if err == io.EOF || n < part {
			break
		}
	}
	return out, nil
}

// OpkgInstalled — `opkg list-installed` (пусто, если opkg нет).
func OpkgInstalled(ctx context.Context) []string {
	out, err := exec.CommandContext(ctx, "opkg", "list-installed").Output()
	if err != nil {
		return nil
	}
	var l []string
	for _, s := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if s = strings.TrimSpace(s); s != "" {
			l = append(l, s)
		}
	}
	return l
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func itoa(i int) string { return fmt.Sprintf("%d", i) }
