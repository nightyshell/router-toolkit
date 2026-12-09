// Package menu — разделы меню Telegram-бота. Верхний уровень повторяет главное меню веб-интерфейса
// KeeneticOS 5.x (Статус → Интернет → Мои сети и Wi-Fi → Сетевые правила → Управление), плюс блок
// «Entware и rtk» для того, чего в веб-интерфейсе нет. Подразделы открываются из своего блока.
package menu

// Блоки верхнего уровня (порядок как в веб-интерфейсе).
const (
	Status  = "📊 Статус"
	Net     = "🌐 Интернет"
	Home    = "📶 Мои сети и Wi-Fi"
	Rules   = "🛡 Сетевые правила"
	Control = "⚙️ Управление"
	Entware = "🧩 Entware и rtk"
)

// Подразделы.
const (
	SysMon  = "🖥 Системный монитор" // Статус → «Системный монитор»
	TrafMon = "📈 Монитор трафика"   // Статус → «Монитор трафика»
	WifiMon = "📶 Монитор Wi-Fi"     // Статус → «Монитор Wi-Fi»

	Remote  = "🔓 Удалённый доступ"      // Сетевые правила (в веб-интерфейсе — «Доменное имя»)
	Storage = "💾 Накопители и USB"      // Управление → «Накопители и устройства»
	Access  = "👤 Пользователи и доступ" // Управление → доступ для отладки и ключи
	Diag    = "🩺 Диагностика"           // Управление → «Диагностика»
	Apps    = "📦 Приложения"            // Entware и rtk: пакеты opkg
)

// Blocks — главное меню.
var Blocks = []string{Status, Net, Home, Rules, Control, Entware}

// Children — подразделы блока (кнопки в конце экрана блока).
var Children = map[string][]string{
	Status:  {SysMon, TrafMon, WifiMon},
	Rules:   {Remote},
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
}

// Resolve — актуальное имя раздела.
func Resolve(sec string) string {
	if n, ok := Aliases[sec]; ok {
		return n
	}
	return sec
}
