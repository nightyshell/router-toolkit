//go:build !no_tgbot

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/pkg"
	"github.com/nightyshell/router-toolkit/internal/render"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
	"github.com/nightyshell/router-toolkit/internal/textx"
	"github.com/nightyshell/router-toolkit/internal/tgbot"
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
	h.Monitor = func(ctx context.Context, page, mode string, limit int) (string, bool, error) {
		return monitorCard(ctx, env, page, mode, limit)
	}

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
		if len(cl) > 200 {
			cl = cl[:200]
		}
		titles := map[string]string{}
		for _, p := range readPolicies() {
			titles[p.ID] = p.Title
		}
		var out []tgbot.Device
		for _, c := range cl {
			out = append(out, tgbot.Device{Name: c.Title(), IP: c.IP, MAC: c.MAC, Online: c.Online, Wifi: c.Wifi,
				Denied: c.Access == "deny", Icon: render.ClientIcon(c), Card: render.ClientCardX(c, titles, ""), C: c, PolTitle: titles[c.Policy]})
		}
		return out, nil
	}
	h.DeviceOp = func(ctx context.Context, mac, op, arg string) error { return deviceOp(ctx, mac, op, arg) }
	h.ClientSet = clientSet
	h.ClientOpts = clientOpts

	// --- Wi-Fi ---
	h.Wifi = func(ctx context.Context) ([]tgbot.WifiNet, error) { return listWifi() }
	h.WifiOp = func(ctx context.Context, id, op, arg string) error { return wifiOp(ctx, id, op, arg) }
	h.WifiSecret = func(ctx context.Context, id string) (string, string, error) {
		if !idRe.MatchString(id) {
			return "", "", errors.New("недопустимый идентификатор")
		}
		// KeenOS 5.1.10 (проверено на железе): дерево конфигурации RCI отдаёт SSID и PSK открытым текстом:
		// GET /rci/interface/<id>/ssid → "Имя", GET /rci/interface/<id>/authentication → {"wpa-psk":{"psk":"…"}}.
		if ssid, pass, err := wifiSecretRCI(id); err == nil && (ssid != "" || pass != "") {
			return ssid, pass, nil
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
	fillUpdateHooks(h, env)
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
		// «interface-name» в show/interface — это псевдоним CLI (AccessPoint, AccessPoint_5G), а не имя
		// Linux; имя Linux (apcli1, br0) спрашиваем отдельно и только для поднятых интерфейсов с адресом.
		linux := ""
		if strings.HasPrefix(botRoute, "iface:") && f.Up && f.Addr != "" {
			linux, _ = r.SystemNameOf(ctx, f.ID)
		}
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
	raw, err := rciRaw("show/ip/hotspot")
	if err != nil {
		return nil, fmt.Errorf("список устройств недоступен: %v", err)
	}
	cl := render.ParseClients(raw)
	if ifs, e := rciRaw("show/interface"); e == nil {
		render.AnnotateBands(cl, ifs)
	}
	return cl, nil
}

func saveConfig(ctx context.Context) error {
	if out, err := ndmcRun(ctx, "system configuration save"); ndmcFailed(out, err) {
		return fmt.Errorf("изменение применено, но не сохранено в память роутера: %v %s", err, textTrunc(out, 200))
	}
	return nil
}

// deviceOp: rename → `known host <имя> <mac>`; deny/permit → `ip hotspot host <mac> deny|permit`
// (хост должен быть зарегистрирован командой known host). Команды из справочника Keenetic CLI.
// На KeenOS 5.1.10 проверено только чтением: узлы конфигурации существуют и имеют ожидаемую форму —
// GET /rci/known/host → {"<имя>":{"mac":"…"}}, GET /rci/ip/hotspot/host → [{"mac","access":"permit"}].
// Сами изменения на железе не выполнялись.

func cleanHostName(name string) string {
	name = strings.NewReplacer(`"`, "", `'`, "", `\`, "", ";", "").Replace(textx.CleanLine(name))
	return strings.TrimSpace(name)
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}
	return s
}

// knownHostNames — имена записей known host с этим MAC (GET /rci/known/host).
func knownHostNames(mac string) []string {
	raw, err := keenetic.New().Raw("known/host")
	if err != nil {
		return nil
	}
	return parseKnownHosts(raw)[strings.ToLower(mac)]
}

// parseKnownHosts: {"<имя>":{"mac":"…"}} → mac → имена.
func parseKnownHosts(raw []byte) map[string][]string {
	var m map[string]struct {
		MAC string `json:"mac"`
	}
	out := map[string][]string{}
	if json.Unmarshal(raw, &m) != nil {
		return out
	}
	for name, v := range m {
		k := strings.ToLower(v.MAC)
		out[k] = append(out[k], name)
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}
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
		name = cleanHostName(name)
		if name == "" {
			return errors.New("пустое имя")
		}
		return runClientCmds(ctx, []clientCmd{{"known host " + quoteArg(name) + " " + mac, false}})
	}
	switch op {
	case "rename":
		old := knownHostNames(mac)
		if err := register(arg); err != nil {
			return err
		}
		// Имя — ключ записи known host (GET /rci/known/host: {"<имя>":{"mac":…}}), поэтому новое имя
		// создаёт вторую запись; старую с тем же MAC убираем. На железе не выполнялось (только чтение).
		newName := cleanHostName(arg)
		for _, n := range old {
			if n != newName {
				if err := runClientCmds(ctx, []clientCmd{{"no known host " + quoteArg(n), true}}); err != nil {
					log.Printf("rename %s: не удалось убрать старое имя %q: %v", mac, n, err)
				}
			}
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
		if err := runClientCmds(ctx, []clientCmd{{"ip hotspot host " + mac + " " + op, false}}); err != nil {
			return err
		}
	default:
		return errors.New("неизвестное действие")
	}
	return saveConfig(ctx)
}

var apRe = regexp.MustCompile(`^(WifiMaster\d+)/AccessPoint(\d+)$`)

// wifiSecretRCI читает SSID и пароль из дерева конфигурации RCI (только чтение).
func wifiSecretRCI(id string) (ssid, pass string, err error) {
	r := keenetic.New()
	if raw, e := r.Raw("interface/" + id + "/ssid"); e == nil {
		_ = json.Unmarshal(raw, &ssid)
	}
	raw, err := r.Raw("interface/" + id + "/authentication")
	if err != nil {
		return ssid, "", err
	}
	var a struct {
		PSK struct {
			PSK string `json:"psk"`
		} `json:"wpa-psk"`
	}
	_ = json.Unmarshal(raw, &a)
	return ssid, a.PSK.PSK, nil
}

// wifiBand: диапазон радиомодуля по его каналу из show/interface (WifiMaster0: channel 3 → 2,4 ГГц,
// WifiMaster1: channel 52 → 5 ГГц на WBR3000UAX). Без канала — по номеру модуля, как принято в Keenetic.
func wifiBand(master string, channel float64) string {
	switch {
	case channel > 0 && channel <= 14:
		return "2,4 ГГц"
	case channel >= 32 && channel < 200:
		return "5 ГГц"
	case master == "WifiMaster0":
		return "2,4 ГГц"
	case master == "WifiMaster1":
		return "5 ГГц"
	}
	return master
}

func listWifi() ([]tgbot.WifiNet, error) {
	raw, err := keenetic.New().Raw("show/interface")
	if err != nil {
		return nil, fmt.Errorf("список сетей недоступен: %v", err)
	}
	var out []tgbot.WifiNet
	all := render.ParseIfaces(raw)
	chans := map[string]float64{}
	for _, f := range all {
		if f.Type == "WifiMaster" {
			ch, _ := strconv.ParseFloat(f.Field("channel"), 64)
			chans[f.ID] = ch
		}
	}
	for _, f := range all {
		m := apRe.FindStringSubmatch(f.ID)
		if m == nil {
			continue
		}
		ssid := f.Field("ssid")
		if !f.Up && ssid == "" {
			continue // неиспользуемая точка доступа
		}
		band := wifiBand(m[1], chans[m[1]])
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
	{"release", "Вышла новая версия rtk"},
}

func fillUpdateHooks(h *tgbot.Hooks, env *core.Env) {
	h.UpdateCheck = func(ctx context.Context) (tgbot.UpdateInfo, error) {
		i, err := updCheck(ctx, env, true)
		return tgbot.UpdateInfo{Current: i.Current, Latest: i.Latest, Notes: i.Notes, Newer: i.Newer, Channel: i.Channel, Fallback: i.Fallback}, err
	}
	h.UpdateChannel = func() string { return updChannel(env) }
	h.SetUpdateChannel = func(ch string) error {
		_, err := selfupdate.SetChannel(env.Cfg, ch)
		return err
	}
	h.UpdateRun = func(ctx context.Context, tag string, out io.Writer) error {
		return updApply(ctx, env, tag, true, out)
	}
	h.BeginUpdate = func(chat, msg int64, tag string) bool { return beginUpdate(version, tag, chat, msg) }
	h.EndUpdate = endUpdateFailed
	h.UpdateProgress = updateProgress
	h.UpdateCurrent = func() string { return version }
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
	h.SetBanner = func(on bool) error { // только по нажатию «📌 Баннер сверху»: новости в флеш не пишутся
		v := "off"
		if on {
			v = "on"
		}
		return env.Cfg.Update(map[string]string{"bot.banner": v})
	}
	h.NotifyQuiet = func() string { return env.Cfg.Str("notify.quiet", "") }
	h.SetQuiet = func(spec string) error { return env.Cfg.Update(map[string]string{"notify.quiet": spec}) }
}
