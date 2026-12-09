//go:build !no_tgbot

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/OWNER/router-toolkit/internal/core"
	"github.com/OWNER/router-toolkit/internal/keenetic"
	"github.com/OWNER/router-toolkit/internal/pkg"
	"github.com/OWNER/router-toolkit/internal/render"
	"github.com/OWNER/router-toolkit/internal/textx"
	"github.com/OWNER/router-toolkit/internal/tgbot"
)

var (
	idRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/_.:-]{0,63}$`)
	macRe = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
)

// fillUIHooks подключает функции мастеров бота: статус, интерфейсы, пакеты, устройства, Wi-Fi, уведомления.
// Все изменения роутера идут через CLI (ndmc) по командам из справочника Keenetic; что именно
// проверено на железе — см. docs/BOT.md.
func fillUIHooks(h *tgbot.Hooks, env *core.Env, route func() string) {
	h.StatusCard = func(ctx context.Context) string { return renderStatus(collectStatus(ctx, env)) }

	// --- интерфейсы ---
	h.Ifaces = func(ctx context.Context) ([]tgbot.IfaceInfo, error) { return listIfaces(ctx, env, route()) }
	h.IfaceSet = func(ctx context.Context, id string, up bool) error {
		list, err := listIfaces(ctx, env, route())
		if err != nil {
			return err
		}
		found := false
		for _, f := range list {
			if f.ID == id {
				found = true
			}
		}
		if !found || !idRe.MatchString(id) {
			return errors.New("такого интерфейса нет")
		}
		word := "down"
		if up {
			word = "up"
		}
		if out, err := keenetic.Ndmc(ctx, "interface "+id+" "+word); err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
		return nil
	}

	// --- пакеты ---
	h.PkgFind = func(ctx context.Context, q string) ([]tgbot.PkgInfo, error) {
		l, err := pkg.Find(ctx, q, 10)
		return toPkgInfo(l, false), err
	}
	h.PkgInstalled = func(ctx context.Context, q string) ([]tgbot.PkgInfo, error) {
		l, err := pkg.Installed(ctx, q)
		if len(l) > 10 {
			l = l[:10]
		}
		return toPkgInfo(l, true), err
	}
	h.PkgCatalog = func(ctx context.Context) []tgbot.PkgInfo {
		have := map[string]bool{}
		if l, err := pkg.Installed(ctx, ""); err == nil {
			for _, p := range l {
				have[p.Name] = true
			}
		}
		var out []tgbot.PkgInfo
		for _, a := range pkg.Popular {
			out = append(out, tgbot.PkgInfo{Name: a.Pkg, Installed: have[a.Pkg]})
		}
		return out
	}
	h.PkgDo = func(ctx context.Context, install bool, name string, out io.Writer) error {
		if !pkg.ValidName(name) {
			return errors.New("недопустимое имя пакета")
		}
		if install {
			if err := pkg.Update(ctx, io.Discard); err != nil {
				fmt.Fprintln(out, "Списки пакетов обновить не удалось:", err)
			}
			return pkg.Install(ctx, out, name)
		}
		return pkg.Remove(ctx, out, name)
	}

	// --- устройства ---
	h.Devices = func(ctx context.Context) ([]tgbot.Device, error) {
		cl, err := hotspotClients()
		if err != nil {
			return nil, err
		}
		if len(cl) > 64 {
			cl = cl[:64]
		}
		var out []tgbot.Device
		for _, c := range cl {
			out = append(out, tgbot.Device{Name: c.Name, IP: c.IP, MAC: c.MAC, Online: c.Online, Wifi: c.Wifi,
				Denied: c.Access == "deny", Icon: render.ClientIcon(c), Card: render.ClientCard(c)})
		}
		return out, nil
	}
	h.DeviceOp = func(ctx context.Context, mac, op, arg string) error { return deviceOp(ctx, mac, op, arg) }

	// --- Wi-Fi ---
	h.Wifi = func(ctx context.Context) ([]tgbot.WifiNet, error) { return listWifi() }
	h.WifiOp = func(ctx context.Context, id, op, arg string) error { return wifiOp(ctx, id, op, arg) }
	h.WifiSecret = func(ctx context.Context, id string) (string, string, error) {
		if !idRe.MatchString(id) {
			return "", "", errors.New("недопустимый идентификатор")
		}
		out, err := keenetic.Ndmc(ctx, "show running-config")
		if err != nil && out == "" {
			return "", "", err
		}
		c, ok := parseWifiConfig(out)[id]
		if !ok || c.Pass == "" {
			return c.SSID, "", nil
		}
		return c.SSID, c.Pass, nil
	}

	fillNotifyHooks(h, env)
}

func toPkgInfo(l []pkg.Pkg, installed bool) []tgbot.PkgInfo {
	out := make([]tgbot.PkgInfo, 0, len(l))
	for _, p := range l {
		out = append(out, tgbot.PkgInfo{Name: p.Name, Version: p.Version, Desc: p.Desc, Installed: installed})
	}
	return out
}

func listIfaces(ctx context.Context, env *core.Env, botRoute string) ([]tgbot.IfaceInfo, error) {
	r := keenetic.New()
	raw, err := r.Raw("show/interface")
	if err != nil {
		return nil, fmt.Errorf("список интерфейсов недоступен: %v", err)
	}
	wan, _ := r.DetectWAN(ctx, env.Cfg.Str("remote.wan_id", ""))
	var out []tgbot.IfaceInfo
	for _, f := range render.ParseIfaces(raw) {
		if !idRe.MatchString(f.ID) {
			continue
		}
		info := tgbot.IfaceInfo{ID: f.ID, Title: f.Title, Type: f.Type, Addr: f.Addr, Up: f.Up}
		linux := f.Field("system-name", "interface-name")
		switch {
		case wan.ID != "" && f.ID == wan.ID:
			info.Warn = "это ваше подключение к интернету (WAN)"
		case strings.HasPrefix(botRoute, "iface:") && linux != "" && strings.TrimPrefix(botRoute, "iface:") == linux:
			info.Warn = "через этот интерфейс бот выходит в Telegram"
		case strings.HasPrefix(f.ID, "Bridge") || f.Type == "Bridge":
			info.Warn = "это домашняя сеть: через неё вы заходите на роутер"
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out, nil
}

func hotspotClients() ([]render.Client, error) {
	raw, err := keenetic.New().Raw("show/ip/hotspot")
	if err != nil {
		return nil, fmt.Errorf("список устройств недоступен: %v", err)
	}
	return render.ParseClients(raw), nil
}

func saveConfig(ctx context.Context) error {
	if out, err := keenetic.Ndmc(ctx, "system configuration save"); err != nil {
		return fmt.Errorf("изменение применено, но не сохранено в память роутера: %v %s", err, out)
	}
	return nil
}

// deviceOp: rename → `known host <имя> <mac>`; deny/permit → `ip hotspot host <mac> deny|permit`
// (хост должен быть зарегистрирован командой known host). Команды из справочника Keenetic CLI
// (archive.keenetic.ru, NDMS 2.xx); на KeenOS 5.1.10 не проверены.
func deviceOp(ctx context.Context, mac, op, arg string) error {
	mac = strings.ToLower(mac)
	if !macRe.MatchString(mac) {
		return errors.New("недопустимый MAC-адрес")
	}
	cl, _ := hotspotClients()
	var cur *render.Client
	for i := range cl {
		if cl[i].MAC == mac {
			cur = &cl[i]
		}
	}
	register := func(name string) error {
		name = strings.NewReplacer(`"`, "", `'`, "", `\`, "", ";", "").Replace(textx.CleanLine(name))
		name = strings.TrimSpace(name)
		if name == "" {
			return errors.New("пустое имя")
		}
		arg := name
		if strings.ContainsAny(name, " \t") {
			arg = `"` + name + `"`
		}
		if out, err := keenetic.Ndmc(ctx, "known host "+arg+" "+mac); err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
		return nil
	}
	switch op {
	case "rename":
		if err := register(arg); err != nil {
			return err
		}
	case "deny", "permit":
		if cur == nil || !cur.Known { // правило можно задать только для зарегистрированного устройства
			name := "device-" + strings.ReplaceAll(mac[9:], ":", "")
			if cur != nil && cur.Name != "" {
				name = cur.Name
			}
			if err := register(name); err != nil {
				return err
			}
		}
		if out, err := keenetic.Ndmc(ctx, "ip hotspot host "+mac+" "+op); err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
	default:
		return errors.New("неизвестное действие")
	}
	return saveConfig(ctx)
}

var apRe = regexp.MustCompile(`^(WifiMaster\d+)/AccessPoint(\d+)$`)

func listWifi() ([]tgbot.WifiNet, error) {
	raw, err := keenetic.New().Raw("show/interface")
	if err != nil {
		return nil, fmt.Errorf("список сетей недоступен: %v", err)
	}
	var out []tgbot.WifiNet
	for _, f := range render.ParseIfaces(raw) {
		m := apRe.FindStringSubmatch(f.ID)
		if m == nil {
			continue
		}
		ssid := f.Field("ssid")
		if !f.Up && ssid == "" {
			continue // неиспользуемая точка доступа
		}
		band := m[1]
		switch m[1] {
		case "WifiMaster0":
			band = "2,4 ГГц" // по умолчанию в Keenetic: Master0 — 2,4, Master1 — 5 ГГц (не проверено на этом роутере)
		case "WifiMaster1":
			band = "5 ГГц"
		}
		guest := m[2] != "0" || strings.Contains(strings.ToLower(f.Field("description", "interface-name")), "guest")
		kind := "Основная"
		if guest {
			kind = "Гостевая"
		}
		out = append(out, tgbot.WifiNet{ID: f.ID, Title: kind + " " + band, SSID: ssid, Up: f.Up, Guest: guest})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func wifiOp(ctx context.Context, id, op, arg string) error {
	nets, err := listWifi()
	if err != nil {
		return err
	}
	ok := false
	for _, n := range nets {
		if n.ID == id {
			ok = true
		}
	}
	if !ok || !idRe.MatchString(id) {
		return errors.New("такой сети нет")
	}
	var cmd string
	switch op {
	case "on":
		cmd = "interface " + id + " up"
	case "off":
		cmd = "interface " + id + " down"
	case "password":
		if why := tgbot.ValidWifiPass(arg); why != "" {
			return errors.New(why)
		}
		cmd = "interface " + id + " authentication wpa-psk " + arg
	default:
		return errors.New("неизвестное действие")
	}
	out, err := keenetic.Ndmc(ctx, cmd)
	if err != nil {
		return fmt.Errorf("%v %s", err, strings.ReplaceAll(out, arg, "***")) // пароль в ошибки не попадает
	}
	return saveConfig(ctx)
}

// --- уведомления: настройки в конфиге, ключи notify.* ---

var notifyKinds = []struct{ ID, Title string }{
	{"new", "Новое устройство в сети"},
	{"net", "Интернет пропал / вернулся"},
	{"storage", "Ошибки флешки"},
	{"resources", "Мало памяти или места"},
	{"updated", "rtk обновился"},
}

func fillNotifyHooks(h *tgbot.Hooks, env *core.Env) {
	h.Notify = func() []tgbot.NotifyKind {
		var out []tgbot.NotifyKind
		for _, k := range notifyKinds {
			out = append(out, tgbot.NotifyKind{ID: k.ID, Title: k.Title, On: env.Cfg.Bool("notify."+k.ID, true)})
		}
		return out
	}
	h.NotifySet = func(id string, on bool) error {
		for _, k := range notifyKinds {
			if k.ID == id {
				return env.Cfg.Update(map[string]string{"notify." + id: fmt.Sprint(on)})
			}
		}
		return errors.New("неизвестный вид уведомления")
	}
	h.NotifyQuiet = func() string { return env.Cfg.Str("notify.quiet", "") }
	h.SetQuiet = func(spec string) error { return env.Cfg.Update(map[string]string{"notify.quiet": spec}) }
}
