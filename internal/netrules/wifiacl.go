package netrules

import (
	"errors"
	"net"
	"strings"
)

// WifiACLMode — режим контроля доступа Wi-Fi по MAC.
type WifiACLMode string

const (
	ACLNone  WifiACLMode = "none"  // Не использовать
	ACLWhite WifiACLMode = "white" // Белый список
	ACLBlack WifiACLMode = "black" // Чёрный список
)

func (m WifiACLMode) Label() string {
	switch m {
	case ACLWhite:
		return "Белый список"
	case ACLBlack:
		return "Чёрный список"
	default:
		return "Не использовать"
	}
}

type WifiACLEntry struct {
	MAC  string
	Name string // из known host, если есть
}

type WifiACLSegment struct {
	Interface string // например WifiMaster0/AccessPoint0
	Segment   string // Основной / Гости / имя описания
	Mode      WifiACLMode
	Entries   []WifiACLEntry
}

// ParseWifiACL извлекает режимы и списки MAC для точек доступа Wi-Fi из `show running-config`.
func ParseWifiACL(cfg string) []WifiACLSegment {
	known := map[string]string{}
	var segs []WifiACLSegment
	var cur *WifiACLSegment

	flush := func() {
		if cur != nil {
			segs = append(segs, *cur)
			cur = nil
		}
	}

	for _, raw := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || trim == "!" {
			if trim == "!" {
				flush()
			}
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		f := strings.Fields(trim)
		if !indented {
			flush()
			if len(f) >= 4 && f[0] == "known" && f[1] == "host" {
				mac := strings.ToLower(f[len(f)-1])
				name := strings.Trim(strings.Join(f[2:len(f)-1], " "), `"`)
				known[mac] = name
			} else if len(f) >= 2 && f[0] == "interface" && strings.Contains(f[1], "AccessPoint") {
				seg := "Сегмент " + f[1]
				if strings.HasSuffix(f[1], "AccessPoint0") {
					seg = "Основной"
				} else if strings.HasSuffix(f[1], "AccessPoint1") {
					seg = "Гости"
				}
				cur = &WifiACLSegment{Interface: f[1], Segment: seg, Mode: ACLNone}
			}
			continue
		}
		if cur == nil || len(f) == 0 {
			continue
		}
		if f[0] == "description" && len(f) >= 2 {
			cur.Segment = strings.Trim(strings.Join(f[1:], " "), `"`)
		} else if len(f) >= 4 && f[0] == "mac" && f[1] == "access-list" && f[2] == "type" {
			switch f[3] {
			case "white":
				cur.Mode = ACLWhite
			case "black":
				cur.Mode = ACLBlack
			default:
				cur.Mode = ACLNone
			}
		} else if len(f) >= 4 && f[0] == "mac" && f[1] == "access-list" && f[2] == "address" {
			mac := strings.ToLower(f[3])
			cur.Entries = append(cur.Entries, WifiACLEntry{MAC: mac})
		}
	}
	flush()
	for i := range segs {
		for j := range segs[i].Entries {
			if n, ok := known[segs[i].Entries[j].MAC]; ok {
				segs[i].Entries[j].Name = n
			}
		}
	}
	return segs
}

// SetWifiACLModeCmds переключает режим блокировки (none / white / black) на точке доступа.
func SetWifiACLModeCmds(iface string, mode WifiACLMode) ([]string, error) {
	if iface == "" {
		return nil, errors.New("не указан интерфейс Wi-Fi")
	}
	if mode != ACLNone && mode != ACLWhite && mode != ACLBlack {
		return nil, errors.New("режим должен быть none, white или black")
	}
	return []string{
		"interface " + sanitizeToken(iface),
		"mac access-list type " + string(mode),
		"exit",
		"system configuration save",
	}, nil
}

// WifiACLMACCmds добавляет (add=true) или удаляет (add=false) MAC из списка доступа точки доступа.
func WifiACLMACCmds(iface, mac string, add bool) ([]string, error) {
	if iface == "" {
		return nil, errors.New("не указан интерфейс Wi-Fi")
	}
	hw, err := net.ParseMAC(strings.TrimSpace(mac))
	if err != nil {
		return nil, errors.New("некорректный MAC-адрес (пример: aa:bb:cc:dd:ee:01)")
	}
	cmd := "mac access-list address " + strings.ToLower(hw.String())
	if !add {
		cmd = "no " + cmd
	}
	return []string{
		"interface " + sanitizeToken(iface),
		cmd,
		"exit",
		"system configuration save",
	}, nil
}
