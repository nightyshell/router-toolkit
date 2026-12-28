package tgbot

import (
	"context"
	"github.com/nightyshell/router-toolkit/internal/render"
	"io"
	"time"
)

// AppInfo — приложение для мастера «Открыть доступ».
type AppInfo struct {
	ID      string
	Name    string
	Port    int
	Running bool // порт слушается
	HTTP    bool
}

// OpenAccess — открытый доступ для мастера «Закрыть доступ».
type OpenAccess struct {
	App     string
	Title   string
	Kind    string
	Detail  string
	Expires time.Time
}

// IfaceInfo — интерфейс для мастера «Включить/выключить интерфейс».
type IfaceInfo struct {
	ID, Title, Type, Addr string
	Up                    bool
	// Warn — почему интерфейс опасно выключать («это ваше подключение к интернету»); пусто = обычный.
	Warn string
}

// PkgInfo — пакет Entware для мастеров установки/удаления.
type PkgInfo struct {
	Name, Version, Desc string
	Installed           bool
}

// Device — устройство домашней сети.
type Device struct {
	Name, IP, MAC string
	Online, Wifi  bool
	Denied        bool          // интернет заблокирован правилом
	Icon          string        // 📶 / 🔌 / ⚪️ / ⛔️
	Card          string        // готовая HTML-карточка
	C             render.Client // разобранный клиент (списки, кнопки карточки)
	PolTitle      string        // название политики доступа клиента ("" — по умолчанию)
}

// PickOpt — вариант выбора (политика, расписание): ID для команды роутера, Title для человека.
type PickOpt struct{ ID, Title string }

// ClientOpts — текущие настройки клиента, прочитанные с роутера (только чтение). Пустое/false+Known=false — «не удалось прочитать».
type ClientOpts struct {
	Policies, Schedules []PickOpt
	Band                string // both | 2.4 | 5 | "" (не прочитано)
	VHT, VHTKnown       bool
	StaticIP            string // постоянный IP ("" — нет)
	StaticKnown         bool
	CurrentIP           string
	UPnP                []string
	UPnPKnown           bool
	Notes               []string // что не удалось прочитать
}

// WifiNet — точка доступа Wi-Fi.
type WifiNet struct {
	ID, Title, SSID string
	Up, Guest       bool
}

// DebugKey — ключ доступа для отладки.
type DebugKey struct{ Type, Fingerprint, Comment string }

// NotifyKind — вид уведомления.
type NotifyKind struct {
	ID, Title string
	On        bool
}

// UpdateInfo — итог проверки новой версии rtk.
type UpdateInfo struct {
	Current, Latest string
	Notes           string
	Newer           bool
	Channel         string
	Fallback        bool // main, но стабильных версий ещё нет
}

// Hooks — внешние функции, которые бот использует для мастеров и настроек.
// Любая может быть nil — соответствующий пункт меню скрывается или сообщает «недоступно».
type Hooks struct {
	Apps   func() []AppInfo
	IPKind func(ctx context.Context) (white bool, text string)
	// IPStatus — короткая строка «белый/серый IP» для текста раздела «🌍 Доменное имя и доступ». Должна
	// отвечать быстро (кеш, короткий тайм-аут); "" — строку не показывать.
	IPStatus func(ctx context.Context) string
	// DDNS — управление профилями DDNS (раздел «🌍 Доменное имя и доступ»). Секреты в DDNSProfile не попадают.
	DDNSList func(ctx context.Context) ([]DDNSProfile, error)
	// DDNSShow — показывать ли DDNS в разделе (nil — всегда). profiles — сколько профилей уже настроено.
	DDNSShow   func(ctx context.Context, profiles int) bool
	DDNSToggle func(ctx context.Context, name string, on bool) error
	DDNSUpdate func(ctx context.Context, name string) error
	DDNSDelete func(ctx context.Context, name string) error
	DDNSAdd    func(ctx context.Context, p DDNSNew) (string, error) // возвращает имя профиля
	Opens      func() []OpenAccess
	// AccessRefresh / AccessClose — кнопки «🔄 Обновить» и «⛔ Закрыть доступ» под сообщением об открытом доступе.
	AccessRefresh func(app string) bool
	AccessClose   func(app string) bool
	// AccessExtend продлевает открытый доступ (туннели) на d; RemoteHeader — HTML открытых доступов для шапки
	// «🔓 Удалённый доступ» (ссылки, сроки, подробности в свёрнутой цитате); "" — открытых туннелей нет.
	AccessExtend func(app string, d time.Duration) bool
	RemoteHeader func() string
	// CloudPub — подключён ли CloudPub (и что показать: «токен ••••abcd»); CloudPubConnect проверяет и сохраняет
	// присланный токен или «email пароль»; CloudPubOff удаляет токен.
	CloudPub        func() (on bool, info string)
	CloudPubConnect func(ctx context.Context, secret string) (string, error)
	CloudPubOff     func() error

	// Доступ для отладки (SSH для помощника). DebugAllowed — может ли этот чат им управлять (только владелец).
	DebugAllowed func(chat int64) bool
	// IsBotOwner — настоящий владелец бота (не администратор): только он управляет администраторами.
	IsBotOwner func(chat int64) bool
	// OwnerChat — Telegram ID владельца (для уведомлений), 0 — неизвестен.
	OwnerChat   func() int64
	DebugKeys   func() []DebugKey
	DebugKeyAdd func(line string) (DebugKey, error)
	DebugKeyDel func(fp string) error
	DebugState  func() (open bool, text string)
	DebugOpen   func(chat, msg int64, hours int) error
	// DebugAct: refresh | extend | close (сообщение chat/msg становится сообщением сессии).
	DebugAct func(chat, msg int64, act string)
	// Rename сохраняет новое имя роутера (в конфиг).
	Rename func(name string) error

	// Monitor — карточки раздела «📊 Статус» (HTML): page sys|traf|wifi, mode (traf: s — скорость, v — объём),
	// limit — сколько строк в топе; more — есть ещё строки.
	Monitor func(ctx context.Context, page, mode string, limit int) (text string, more bool, err error)
	// StatusCard — карточка «📟 Статус» (HTML).
	StatusCard func(ctx context.Context) string

	Ifaces   func(ctx context.Context) ([]IfaceInfo, error)
	IfaceSet func(ctx context.Context, id string, up bool) error

	PkgFind      func(ctx context.Context, q string) ([]PkgInfo, error)
	PkgInstalled func(ctx context.Context, q string) ([]PkgInfo, error)
	PkgCatalog   func(ctx context.Context) []PkgInfo
	PkgDo        func(ctx context.Context, install bool, name string, out io.Writer) error

	Devices  func(ctx context.Context) ([]Device, error)
	DeviceOp func(ctx context.Context, mac, op, arg string) error // op: rename | deny | permit
	// Управление клиентом (только владелец). act: register | unregister | wake | policy | schedule | priority |
	// limit | ip | band | vht. Возвращает пояснение; ошибка — отказ роутера (показывается в боте).
	// Блокировка на время самообновления (v0.1.21): BeginUpdate(chat, msg, tag) пишет файл блокировки и возвращает false,
	// если обновление уже идёт; EndUpdate снимает её при неудаче.
	BeginUpdate func(chat, msg int64, tag string) bool
	EndUpdate   func()
	// UpdateProgress запоминает сообщение о ходе обновления (чат, сообщение), чтобы после перезапуска его отредактировать.
	UpdateProgress func(chat, msg int64)
	// UpdateCurrent — текущая версия rtk (для сообщения о неудаче).
	UpdateCurrent func() string
	ClientSet     func(ctx context.Context, mac, act, arg string) (string, error)
	ClientOpts    func(ctx context.Context, mac string) (ClientOpts, error)

	Wifi       func(ctx context.Context) ([]WifiNet, error)
	WifiOp     func(ctx context.Context, id, op, arg string) error // op: on | off | password
	WifiSecret func(ctx context.Context, id string) (ssid, pass string, err error)

	// Самообновление rtk (только владелец — по DebugAllowed): проверка и установка выпуска tag с перезапуском.
	UpdateCheck      func(ctx context.Context) (UpdateInfo, error)
	UpdateRun        func(ctx context.Context, tag string, out io.Writer) error
	UpdateChannel    func() string
	SetUpdateChannel func(channel string) error
	// IsDetached — сообщение chat/msg отдельное (сессия отладки): по данным демона, на случай перезапуска бота.
	IsDetached func(chat, msg int64) bool

	Notify    func() []NotifyKind
	NotifySet func(id string, on bool) error
	// SetBanner сохраняет настройку «📌 Баннер сверху» (вызывается только по нажатию; nil — только в памяти).
	SetBanner   func(on bool) error
	NotifyQuiet func() string // "" | "23:00-07:00"
	SetQuiet    func(spec string) error

	// Раздел «💾 Накопители и USB» в одном окне. StorageView(path) — HTML экрана и кнопки: "" — обзор,
	// "d:sda" — карточка диска, "p:sda1" — раздел и т.д. (данные кнопок «sv:<path>» и «sa:<действие>» ≤ 64 байт).
	// StorageAct выполняет действие (только владелец) и возвращает экран, на который вернуться.
	StorageView func(ctx context.Context, path string) (html string, rows [][][2]string)
	// prog — ход действия (можно звать часто: бот сам ограничивает правки сообщения).
	StorageAct func(ctx context.Context, act string, out io.Writer, prog func(ActProgress)) (back string, err error)
	// StorageTitle — заголовок действия для первого же экрана хода (например «⚡ Тест скорости sda1 (16 МБ)»).
	StorageTitle func(act string) string
}

// ActProgress — ход долгого действия для живого экрана: Title — что делаем, этап Step/Steps (0 — без номера),
// Done/Total байт (Total == 0 — без процента), Rate — байт/с.
type ActProgress struct {
	Title       string
	Step, Steps int
	Stage       string
	Done, Total uint64
	Rate        float64
}

// DDNSProfile — профиль DDNS для экрана управления (без логина и пароля).
type DDNSProfile struct {
	Name, Provider, Domain, Status string
	Enabled                        bool
	Ifaces                         []string
}

// DDNSNew — новый профиль из мастера. Password живёт только до вызова Hooks.DDNSAdd.
type DDNSNew struct {
	Type, Domain, Username, Password, URL string
}
