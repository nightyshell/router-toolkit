package keenetic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	Menu   string
	Title  string
	Path   string // RCI GET
	Custom string // особый способ (фоновый процесс RCI): "log" | "components"
	CLI    string // ndmc для изменений; %s — аргумент
	Danger bool
	Ev     Evidence
}

var Features = []Feature{
	{ID: "version", Menu: "📊 Система", Title: "Модель и версия прошивки", Path: "show/version", Ev: UsedByOthers},
	{ID: "system", Menu: "📊 Система", Title: "CPU, память, swap, аптайм", Path: "show/system", Ev: Documented},
	{ID: "processes", Menu: "📊 Система", Title: "Процессы NDMS", Path: "show/processes", Ev: Documented},
	{ID: "log", Menu: "📜 Журнал", Title: "Системный журнал (последние записи)", Custom: "log", Ev: OnHardware},
	{ID: "ifaces", Menu: "🌐 Интернет", Title: "Интерфейсы", Path: "show/interface", Ev: UsedByOthers},
	{ID: "wans", Menu: "🌐 Интернет", Title: "WAN-подключения", Path: "show/wans", Ev: UsedByOthers},
	{ID: "internet", Menu: "🌐 Интернет", Title: "Статус интернета", Path: "show/internet/status", Ev: Documented},
	{ID: "routes", Menu: "🌐 Интернет", Title: "Таблица маршрутов", Path: "show/ip/route", Ev: Documented},
	{ID: "clients", Menu: "👥 Клиенты", Title: "Устройства в сети (hotspot)", Path: "show/ip/hotspot", Ev: Documented},
	{ID: "dhcp", Menu: "👥 Клиенты", Title: "Аренды DHCP", Path: "show/ip/dhcp/bindings", Ev: Documented},
	{ID: "wifi", Menu: "📶 Wi-Fi", Title: "Подключённые Wi-Fi клиенты", Path: "show/associations", Ev: Documented},
	{ID: "nat", Menu: "🔀 Правила", Title: "NAT / проброс портов", Path: "show/ip/nat", Ev: Documented},
	{ID: "upnp", Menu: "🔀 Правила", Title: "UPnP-пробросы", Path: "show/upnp/redirect", Ev: Documented},
	{ID: "usb", Menu: "💾 Накопители", Title: "USB-устройства (NDMS)", Path: "show/usb", Ev: Documented},
	{ID: "components", Menu: "⬆️ Обновления", Title: "Компоненты и обновления", Custom: "components", Ev: OnHardware},
	{ID: "reboot", Menu: "📊 Система", Title: "Перезагрузить роутер", CLI: "system reboot", Danger: true, Ev: Documented},
	{ID: "save", Menu: "📊 Система", Title: "Сохранить конфигурацию", CLI: "system configuration save", Ev: UsedByOthers},
	{ID: "iface_up", Menu: "🌐 Интернет", Title: "Включить интерфейс: iface_up <id>", CLI: "interface %s up", Danger: true, Ev: Documented},
	{ID: "iface_down", Menu: "🌐 Интернет", Title: "Выключить интерфейс: iface_down <id>", CLI: "interface %s down", Danger: true, Ev: Unverified},
}

// Ndmc выполняет команду CLI NDMS (ndmc есть в прошивке Keenetic; используется Flashkeen и др.).
func Ndmc(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ndmc", "-c", cmd).CombinedOutput()
	return string(out), err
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
		s = s[:limit] + "\n…(обрезано)"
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
