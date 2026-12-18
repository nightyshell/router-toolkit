//go:build !no_storage

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/nightyshell/router-toolkit/internal/backup"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/storage"
)

type backupMod struct{}

func init() { core.Register(backupMod{}) }

func (backupMod) Name() string                           { return "backup" }
func (backupMod) Start(context.Context, *core.Env) error { return nil }

func (backupMod) Commands() []core.Command {
	return []core.Command{
		{Name: "create", Label: "Создать бэкап Entware", Help: "резервная копия /opt на USB-раздел (права 0600)", TG: true, Admin: true, Menu: menu.Storage, Run: cmdBackupCreate},
		{Name: "list", Label: "Бэкапы Entware", Help: "список, отправка в Telegram, восстановление, удаление", TG: true, Menu: menu.Storage, Run: cmdBackupList},
	}
}

func backupDestDir(env *core.Env) (string, error) {
	if custom := env.Cfg.Str("backup.dir", ""); custom != "" {
		return custom, nil
	}
	// Приоритет: BACKUP → RTKBACK → RTK/backup → DATA/rtk-backup
	if p := findUSBDir("BACKUP", "RTKBACK"); p != "" {
		return filepath.Join(p, backup.SubDir), nil
	}
	if p := findUSBDir("RTK"); p != "" {
		return filepath.Join(p, "backup"), nil
	}
	if p := findUSBDir("DATA", "RTKDATA"); p != "" {
		return filepath.Join(p, backup.SubDir), nil
	}
	return "", errors.New("не найден USB-раздел для резервных копий (BACKUP / RTK / DATA). Разметьте накопитель или задайте backup.dir")
}

func cmdBackupCreate(ctx context.Context, env *core.Env, a []string) error {
	dst, err := backupDestDir(env)
	if err != nil {
		return err
	}
	withLogs := false
	for _, x := range a {
		if x == "--with-logs" {
			withLogs = true
		}
	}
	if env.Progress != nil {
		env.Progress("⏳ Создаю резервную копию /opt…")
	}
	path, man, err := backup.Create(ctx, backup.Options{
		Root:     "/opt",
		DestDir:  dst,
		Version:  version,
		Arch:     runtime.GOARCH,
		WithLogs: withLogs,
		Packages: backup.OpkgInstalled(ctx),
	})
	if err != nil {
		return err
	}
	keep := parseIntOr(env.Cfg.Str("backup.keep", "5"), 5)
	removed := backup.Retain(dst, keep)
	st, _ := os.Stat(path)
	var sz uint64
	if st != nil {
		sz = uint64(st.Size())
	}
	rlog.PersistEvent("backup create: %s (%s, файлов %d)", filepath.Base(path), storage.Human(sz), man.Files)
	fmt.Fprintf(env.Out, "✅ Резервная копия создана: %s\n", filepath.Base(path))
	fmt.Fprintf(env.Out, "Размер архива: %s · Файлов: %d · Прав: 0600\n", storage.Human(sz), man.Files)
	fmt.Fprintf(env.Out, "Каталог: %s\n", dst)
	if len(man.Warnings) > 0 {
		fmt.Fprintf(env.Out, "Предупреждений: %d (файлы менялись во время чтения — не критично)\n", len(man.Warnings))
	}
	if len(removed) > 0 {
		fmt.Fprintf(env.Out, "Ротация (оставлено %d): удалено старых копий %d\n", keep, len(removed))
	}
	fmt.Fprintln(env.Out, "\n⚠️ Архив содержит rtk.conf, токен бота и пароли приложений — храните в тайне.")
	return nil
}

func cmdBackupList(ctx context.Context, env *core.Env, _ []string) error {
	dst, err := backupDestDir(env)
	if err != nil {
		return err
	}
	list := backup.List(dst)
	if len(list) == 0 {
		fmt.Fprintf(env.Out, "В %s пока нет резервных копий.\n", dst)
		return nil
	}
	var ch []core.Choice
	for _, e := range list {
		ver := ""
		if e.Manifest != nil && e.Manifest.RTKVersion != "" {
			ver = " · " + e.Manifest.RTKVersion
		}
		ch = append(ch, core.Choice{
			ID:    e.Name,
			Label: fmt.Sprintf("%s · %s%s", e.Created.Format("02.01 15:04"), storage.Human(uint64(e.Size)), ver),
		})
	}
	name, err := env.UI.Choose(ctx, fmt.Sprintf("💾 Резервные копии Entware (%d шт., %s):\nВыберите копию для действий:", len(list), dst), ch)
	if err != nil {
		return err
	}
	var sel backup.Entry
	for _, e := range list {
		if e.Name == name {
			sel = e
		}
	}
	actions := []core.Choice{
		{ID: "send", Label: "📤 Прислать в Telegram"},
		{ID: "restore", Label: "♻️ Восстановить в /opt", Danger: true},
		{ID: "delete", Label: "🗑 Удалить копию", Danger: true},
		{ID: "retain", Label: "🧹 Оставить последние 3 копии"},
	}
	act, err := env.UI.Choose(ctx, fmt.Sprintf("Копия %s\nРазмер: %s\nСоздана: %s",
		sel.Name, storage.Human(uint64(sel.Size)), sel.Created.Format("02.01.2006 15:04")), actions)
	if err != nil {
		return err
	}
	switch act {
	case "send":
		return sendBackupToTG(ctx, env, sel)
	case "delete":
		ok, err := env.UI.Confirm(ctx, "Удалить резервную копию "+sel.Name+"?", sel.Name)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		if err := backup.Delete(dst, sel.Name); err != nil {
			return err
		}
		rlog.PersistEvent("backup delete: %s", sel.Name)
		fmt.Fprintln(env.Out, "🗑 Копия удалена:", sel.Name)
		return nil
	case "retain":
		rm := backup.Retain(dst, 3)
		fmt.Fprintf(env.Out, "🧹 Удалено старых копий: %d (оставлено до 3).\n", len(rm))
		return nil
	case "restore":
		man, err := backup.ReadManifest(sel.Path)
		if err != nil {
			return fmt.Errorf("проверка архива перед восстановлением: %w", err)
		}
		// Двойное подтверждение восстановления.
		step1, err := env.UI.Choose(ctx, fmt.Sprintf("⚠️ Восстановление %s\nВерсия rtk: %s · Файлов: %d\n\nФайлы в /opt будут перезаписаны поверх (var/run пропускается). После восстановления рекомендуется перезапуск rtk.",
			sel.Name, man.RTKVersion, man.Files),
			[]core.Choice{{ID: "go", Label: "Да, перейти к подтверждению", Danger: true}, {ID: "no", Label: "Отмена"}})
		if err != nil || step1 != "go" {
			return core.ErrCancelled
		}
		ok, err := env.UI.Confirm(ctx, "Последнее подтверждение: перезаписать /opt из "+sel.Name+"?", "/opt")
		if err != nil || !ok {
			return core.ErrCancelled
		}
		n, err := backup.Extract(sel.Path, "/opt", []string{"var/run", "var/lock"})
		if err != nil {
			return err
		}
		rlog.PersistEvent("backup restore: %s (%d объектов в /opt)", sel.Name, n)
		fmt.Fprintf(env.Out, "✅ Восстановлено объектов: %d из %s. Перезапустите демон (/opt/etc/init.d/S99rtk restart).\n", n, sel.Name)
		return nil
	}
	return nil
}

const tgMaxBytes = 50 << 20
const tgPartBytes = 48 << 20

func sendBackupToTG(ctx context.Context, env *core.Env, e backup.Entry) error {
	if env.SendFile == nil {
		fmt.Fprintf(env.Out, "Файл копии: %s (%s)\n", e.Path, storage.Human(uint64(e.Size)))
		return nil
	}
	if e.Size <= tgMaxBytes {
		if env.Progress != nil {
			env.Progress("📤 Отправляю архив в Telegram…")
		}
		if err := env.SendFile(ctx, e.Path, "💾 Бэкап Entware: "+e.Name+" (⚠️ содержит конфиги и токены)"); err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "✅ Архив отправлен в Telegram.")
		return nil
	}
	// > 50 МБ → режем на части по 48 МБ и отправляем по очереди, затем удаляем временные части.
	if env.Progress != nil {
		env.Progress("✂️ Архив больше 50 МБ — делю на части по 48 МБ…")
	}
	parts, err := backup.Split(e.Path, tgPartBytes)
	defer func() {
		for _, p := range parts {
			os.Remove(p)
		}
	}()
	if err != nil {
		return err
	}
	for i, p := range parts {
		cap := fmt.Sprintf("💾 %s — часть %d из %d", e.Name, i+1, len(parts))
		if i == len(parts)-1 {
			cap += "\nСборка: cat " + e.Name + ".part* > " + e.Name
		}
		if err := env.SendFile(ctx, p, cap); err != nil {
			return fmt.Errorf("часть %d/%d: %w", i+1, len(parts), err)
		}
	}
	fmt.Fprintf(env.Out, "✅ Отправлено частей: %d. Для сборки: cat %s.part* > %s\n", len(parts), e.Name, e.Name)
	return nil
}
