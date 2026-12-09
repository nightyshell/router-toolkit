package keenetic

import (
	"github.com/nightyshell/router-toolkit/internal/menu"

	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Evidence — насколько подтверждено, что функция доступна.
type Evidence string

const (
	// UsedByOthers: путь RCI реально используется сторонними проектами на KeeneticOS 4/5.
	UsedByOthers Evidence = "rci-used"
	// Documented: команда описана в «Справочнике команд» Keenetic (OS 2.15, KN-1810);
	// на 5.1 и на портированной сборке не проверялась.
	Documented Evidence = "cli-doc"
	// Unverified: предположение, нужно проверить на устройстве.
	Unverified Evidence = "unverified"
	// OnHardware: проверено на Cudy WBR3000UAX, KeenOS 5.1.10, 2026-12-03.
	OnHardware Evidence = "hw-5.1.10"
)

// Feature — функция веб-интерфейса, доступная боту.
// Чтение — GET /rci/<Path> (JSON), изменение — `ndmc -c "<CLI>"` (синтаксис CLI из справочника).
type Feature struct {
	ID     string
	Label  string // короткая подпись кнопки в боте
	Menu   string
	Title  string
	Path   string // RCI GET
	Custom string // особый способ (фоновый процесс RCI): "log" | "components"
	CLI    string // ndmc для изменений; %s — аргумент
	Danger bool
	Warn   string // предупреждение в вопросе подтверждения
	Ev     Evidence
}

// Названия разделов меню бота (см. docs/BOT.md). Основные — для обычного пользователя,
// Названия и дерево — internal/menu (как главное меню веб-интерфейса KeeneticOS).
const (
	MenuStatus  = menu.Status
	MenuNet     = menu.Net
	MenuHome    = menu.Home
	MenuRules   = menu.Rules
	MenuRemote  = menu.Remote
	MenuStorage = menu.Storage
	MenuApps    = menu.Apps
	MenuControl = menu.Control
	MenuDiag    = menu.Diag
)

var Features = []Feature{
	{ID: "version", Label: "Модель и версии", Menu: MenuControl, Title: "Модель и версия прошивки", Path: "show/version", Ev: UsedByOthers},
	{ID: "system", Label: "Нагрузка и память", Menu: MenuStatus, Title: "CPU, память, swap, аптайм", Path: "show/system", Ev: Documented},
	{ID: "processes", Label: "Процессы роутера", Menu: MenuStatus, Title: "Процессы NDMS", Path: "show/processes", Ev: Documented},
	{ID: "log", Label: "Полный журнал", Menu: MenuDiag, Title: "Системный журнал (последние записи)", Custom: "log", Ev: OnHardware},
	{ID: "events", Label: "Важные события", Menu: MenuStatus, Title: "Важные события журнала", Custom: "events", Ev: Unverified},
	{ID: "ifaces", Label: "Интерфейсы", Menu: MenuNet, Title: "Интерфейсы", Path: "show/interface", Ev: UsedByOthers},
	{ID: "wans", Label: "Подключение к провайдеру", Menu: MenuNet, Title: "WAN-подключения", Path: "show/wans", Ev: UsedByOthers},
	{ID: "internet", Label: "Состояние интернета", Menu: MenuNet, Title: "Статус интернета", Path: "show/internet/status", Ev: Documented},
	{ID: "routes", Label: "Таблица маршрутов", Menu: MenuRules, Title: "Таблица маршрутов", Path: "show/ip/route", Ev: Documented},
	{ID: "clients", Label: "Список клиентов", Menu: MenuHome, Title: "Устройства в сети (hotspot)", Path: "show/ip/hotspot", Ev: Documented},
	{ID: "dhcp", Label: "Аренды DHCP", Menu: MenuHome, Title: "Аренды DHCP", Path: "show/ip/dhcp/bindings", Ev: Documented},
	{ID: "wifi", Label: "Wi-Fi клиенты", Menu: MenuHome, Title: "Подключённые Wi-Fi клиенты", Path: "show/associations", Ev: Documented},
	{ID: "nat", Label: "NAT и проброс портов", Menu: MenuRules, Title: "NAT / проброс портов", Path: "show/ip/nat", Ev: Documented},
	{ID: "upnp", Label: "UPnP-пробросы", Menu: MenuRules, Title: "UPnP-пробросы", Path: "show/upnp/redirect", Ev: Documented},
	{ID: "usb", Label: "USB-устройства", Menu: MenuStorage, Title: "USB-устройства (NDMS)", Path: "show/usb", Ev: Documented},
	{ID: "components", Label: "Компоненты прошивки", Menu: MenuControl, Title: "Компоненты и обновления", Custom: "components", Ev: OnHardware},
	{ID: "fwcheck", Label: "Обновление прошивки", Menu: MenuControl, Title: "Проверка обновлений прошивки", Custom: "fwcheck", Ev: Unverified},
	{ID: "reboot", Label: "Перезагрузить роутер", Menu: MenuControl, Title: "Перезагрузить роутер", CLI: "system reboot", Danger: true, Ev: Documented,
		Warn: "Роутер перезагрузится, интернет и бот пропадут минуты на 2."},
	{ID: "save", Label: "Сохранить настройки", Menu: MenuControl, Title: "Сохранить конфигурацию", CLI: "system configuration save", Ev: UsedByOthers},
	{ID: "iface_up", Label: "Включить интерфейс", Menu: "", Title: "Включить интерфейс", CLI: "interface %s up", Danger: true, Ev: Documented},
	{ID: "iface_down", Label: "Выключить интерфейс", Menu: "", Title: "Выключить интерфейс", CLI: "interface %s down", Danger: true, Ev: Unverified},
}

// Ndmc выполняет команду CLI NDMS (ndmc есть в прошивке Keenetic; используется Flashkeen и др.).
func Ndmc(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ndmc", "-c", cmd).CombinedOutput()
	return textx.CleanCLI(string(out)), err
}

// Pretty превращает JSON RCI в компактный текст «ключ: значение»,
// без загрузки всего дерева в структуры (экономия RAM), с обрезкой по limit символов.
func Pretty(raw json.RawMessage, limit int) string {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return string(raw)
	}
	var sb strings.Builder
	walk(&sb, "", v, 0)
	s := sb.String()
	if len(s) > limit {
		s = textx.TruncBytes(s, limit, "\n…(обрезано)")
	}
	return s
}

func walk(sb *strings.Builder, key string, v any, depth int) {
	ind := strings.Repeat("  ", depth)
	switch t := v.(type) {
	case map[string]any:
		if key != "" {
			fmt.Fprintf(sb, "%s%s:\n", ind, key)
			depth++
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(sb, k, t[k], depth)
		}
	case []any:
		for i, e := range t {
			walk(sb, fmt.Sprintf("%s[%d]", key, i), e, depth)
		}
	default:
		fmt.Fprintf(sb, "%s%s: %v\n", ind, key, t)
	}
}

// Raw: GET без разбора.
func (r *RCI) Raw(path string) (json.RawMessage, error) {
	var m json.RawMessage
	err := r.Get(path, &m)
	return m, err
}
