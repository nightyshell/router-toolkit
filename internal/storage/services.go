package storage

// Расширяемый механизм «сервис на разделе» (v0.1.22):
// пользовательский раздел (SHARE или DATA) может использоваться любым сервисом хранения:
// Samba/SMB, FTP/SFTP, торрент (Transmission), DLNA/медиа, WebDAV, Time Machine и др.
// Приоритет — встроенные компоненты KeeneticOS (проверка через GET /rci/show/version или show/components);
// пакеты Entware предлагаются только если встроенного компонента нет.
// Раздел BACKUP (и APPS) НИКОГДА не шарится — там rtk.conf, токены и пароли.

import (
	"errors"
	"fmt"
	"strings"
)

// ServiceSpec — описание одного сервиса хранения.
type ServiceSpec struct {
	ID          string   // smb, ftp, torrent, dlna, webdav, timemachine
	Name        string   // понятное название
	Desc        string   // назначение
	Components  []string // имена компонентов KeeneticOS (любой из них = встроенный компонент установлен)
	NdmcHint    string   // команда/ориентир CLI KeeneticOS для привязки каталога (помечается [?] если не проверена)
	EntwarePkg  string   // запасной пакет opkg, если встроенного компонента нет
	Unverified  bool     // команды привязки не проверены на реальном железе
}

// ServiceRegistry — расширяемый список сервисов на разделе.
var ServiceRegistry = []ServiceSpec{
	{
		ID:         "smb",
		Name:       "Samba / SMB (общие папки Windows/macOS)",
		Desc:       "Сетевой доступ к файлам по SMB",
		Components: []string{"tsmb", "cifs"},
		NdmcHint:   "cifs share <имя> <метка>:/<каталог>",
		EntwarePkg: "samba4-server",
		Unverified: true,
	},
	{
		ID:         "ftp",
		Name:       "FTP / SFTP",
		Desc:       "Доступ к файлам по FTP/SFTP",
		Components: []string{"ftp", "sftp"},
		NdmcHint:   "ftp-server share <метка>:/<каталог>",
		EntwarePkg: "vsftpd",
		Unverified: true,
	},
	{
		ID:         "torrent",
		Name:       "Торрент-клиент (Transmission)",
		Desc:       "Закачка торрентов на USB-раздел",
		Components: []string{"transmission"},
		NdmcHint:   "torrent directory <метка>:/downloads",
		EntwarePkg: "transmission-daemon-openssl",
		Unverified: true,
	},
	{
		ID:         "dlna",
		Name:       "DLNA / медиасервер",
		Desc:       "Просмотр видео/фото на ТВ в домашней сети",
		Components: []string{"dlna"},
		NdmcHint:   "dlna db-directory <метка>:/dlna",
		EntwarePkg: "minidlna",
		Unverified: true,
	},
	{
		ID:         "webdav",
		Name:       "WebDAV",
		Desc:       "Доступ к файлам по HTTP/WebDAV",
		Components: []string{"webdav"},
		NdmcHint:   "webdav share <метка>:/<каталог>",
		EntwarePkg: "rclone",
		Unverified: true,
	},
	{
		ID:         "timemachine",
		Name:       "Time Machine (резервные копии macOS)",
		Desc:       "Сетевой том для резервного копирования macOS",
		Components: []string{"afp", "tsmb"},
		NdmcHint:   "afp share <имя> <метка>:/TimeMachine",
		EntwarePkg: "netatalk",
		Unverified: true,
	},
}

// ServiceOption — результат сопоставления ServiceSpec с установленными компонентами KeeneticOS.
type ServiceOption struct {
	Spec       ServiceSpec
	UseBuiltin bool   // true — есть встроенный компонент KeeneticOS (Entware не нужен)
	MatchedCmp string // имя найденного компонента KeeneticOS
}

// ResolveServices определяет для каждого сервиса: использовать встроенный компонент KeeneticOS
// или предложить пакет Entware (только когда встроенного компонента нет).
func ResolveServices(installedComponents []string) []ServiceOption {
	have := map[string]bool{}
	for _, c := range installedComponents {
		have[strings.ToLower(strings.TrimSpace(c))] = true
	}
	var out []ServiceOption
	for _, s := range ServiceRegistry {
		opt := ServiceOption{Spec: s}
		for _, c := range s.Components {
			if have[strings.ToLower(c)] {
				opt.UseBuiltin = true
				opt.MatchedCmp = c
				break
			}
		}
		out = append(out, opt)
	}
	return out
}

// CanSharePartition запрещает отдавать в общий доступ разделы BACKUP и APPS (там токены и бинарники rtk).
func CanSharePartition(role, label string) error {
	lbl := strings.ToUpper(strings.TrimSpace(label))
	if role == RoleBackup || lbl == "BACKUP" || lbl == "RTKBACK" {
		return errors.New("раздел BACKUP содержит rtk.conf, токены и пароли — открывать к нему общий доступ запрещено")
	}
	if role == RoleApps || role == RoleSingle || lbl == "APPS" || lbl == "RTK" || lbl == "RTKUTIL" {
		return fmt.Errorf("раздел %s хранит приложения и данные rtk — используйте для общих сервисов раздел SHARE или DATA", lbl)
	}
	return nil
}
