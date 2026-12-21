// Package menu — разделы меню Telegram-бота. Верхний уровень повторяет главное меню веб-интерфейса
// KeeneticOS 5.1 (Статус → Интернет → Мои сети и Wi-Fi → Сетевые правила → Управление), плюс блок
// «Дополнительно» (Entware, пакеты и настройки rtk). Подразделы открываются из своего блока.
package menu

import "strings"

// Блоки верхнего уровня (порядок как в веб-интерфейсе).
const (
	Status  = "📊 Статус"
	Net     = "🌐 Интернет"
	Home    = "📶 Мои сети и Wi-Fi"
	Rules   = "🛡 Сетевые правила"
	Control = "⚙️ Управление"
	Entware = "🧩 Дополнительно"
)

// Подразделы.
const (
	SysMon  = "🖥 Системный монитор" // Статус → «Системный монитор»
	TrafMon = "📈 Монитор трафика"   // Статус → «Монитор трафика»
	WifiMon = "📶 Монитор Wi-Fi"     // Статус → «Монитор Wi-Fi»

	// Сетевые правила (6 подразделов как в KeeneticOS 5.1):
	Filters  = "🔍 Интернет-фильтры"       // Профили DNS (IPv4 / IPv6 / DoT / DoH)
	Firewall = "🧱 Межсетевой экран"       // Правила IPv4 / IPv6 по интерфейсам
	PortFwd  = "🔀 Переадресация портов"   // NAT IPv4 / IPv6 и UPnP
	Routing  = "🗺 Маршрутизация"          // IPv4 / IPv6 и маршруты DNS (object-group fqdn)
	Domain   = "🌍 Доменное имя и доступ"  // статус белого/серого IP, DDNS и «Удалённый доступ»
	WifiACL  = "📶 Контроль доступа Wi-Fi" // Белый/чёрный список MAC по сегментам

	Remote  = "🔓 Удалённый доступ"      // Доменное имя → удалённый доступ к веб-приложениям
	Storage = "💾 Накопители и USB"      // Управление → «Накопители и устройства»
	Access  = "👤 Пользователи и доступ" // Управление → доступ для отладки и ключи
	Diag    = "🩺 Диагностика"           // Управление → «Диагностика»
	Apps    = "📦 Приложения"            // Дополнительно: пакеты opkg и каталог утилит
)

// Blocks — главное меню.
var Blocks = []string{Status, Net, Home, Rules, Control, Entware}

// Children — подразделы блока (кнопки в конце экрана блока).
var Children = map[string][]string{
	Status:  {SysMon, TrafMon, WifiMon},
	Rules:   {Filters, Firewall, PortFwd, Routing, Domain, WifiACL},
	Domain:  {Remote},
	Control: {Storage, Access, Diag},
	Entware: {Apps},
}

// Parent — куда ведёт «◀️ Назад» из раздела ("" — в главное меню).
func Parent(sec string) string {
	for p, cs := range Children {
		for _, c := range cs {
			if c == sec {
				return p
			}
		}
	}
	return ""
}

// Breadcrumb — полный путь раздела через « › » (поддерживает вложенность > 1 уровня).
func Breadcrumb(sec string) string {
	parts := []string{sec}
	for p := Parent(sec); p != "" && len(parts) < 8; p = Parent(p) {
		parts = append([]string{p}, parts...)
	}
	return strings.Join(parts, " › ")
}

// Monitor — ключ карточки монитора для раздела ("" — обычный раздел).
func Monitor(sec string) string {
	switch sec {
	case SysMon:
		return "sys"
	case TrafMon:
		return "traf"
	case WifiMon:
		return "wifi"
	}
	return ""
}

// MonitorSection — раздел по ключу карточки.
func MonitorSection(key string) string {
	return map[string]string{"sys": SysMon, "traf": TrafMon, "wifi": WifiMon}[key]
}

// Aliases — старые названия разделов (кнопки в старых сообщениях продолжают работать).
var Aliases = map[string]string{
	"💾 Флешка":        Storage,
	"⚙️ Обслуживание": Control,
	"🛠 Для опытных":   Diag,
	"🧩 Entware и rtk": Entware,
	"🌍 Доменное имя":  Domain,
}

// Resolve — актуальное имя раздела.
func Resolve(sec string) string {
	if n, ok := Aliases[sec]; ok {
		return n
	}
	return sec
}

// IDs — короткие латинские имена разделов (для ссылок /start go_m_<id> в «хлебных крошках»).
var IDs = map[string]string{
	Status: "status", Net: "net", Home: "home", Rules: "rules", Control: "control", Entware: "extra",
	SysMon: "sysmon", TrafMon: "trafmon", WifiMon: "wifimon", Filters: "filters", Firewall: "firewall",
	PortFwd: "portfwd", Routing: "routing", Domain: "domain", WifiACL: "wifiacl", Remote: "remote",
	Storage: "storage", Access: "access", Diag: "diag", Apps: "apps",
}

// ByID — раздел по короткому имени ("" — нет такого).
func ByID(id string) string {
	for sec, i := range IDs {
		if i == id {
			return sec
		}
	}
	return ""
}
