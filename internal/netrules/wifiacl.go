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
	Interface string // например Bridge0 или WifiMaster0/AccessPoint0
	Segment   string // Основной / Гости / description / rename
	Mode      WifiACLMode
	Entries   []WifiACLEntry
}

// ParseWifiACL извлекает активные (up) сегменты Bridge* и точки доступа WifiMaster*/AccessPoint*
// с их режимами mac access-list и списками MAC из `show running-config`.
// Выключенные (down) AccessPoint-интерфейсы пропускаются, чтобы не засорять список.
func ParseWifiACL(cfg string) []WifiACLSegment {
	known := map[string]string{}
	type rawSeg struct {
		seg    WifiACLSegment
		hasACL bool
		isDown bool
		isAP   bool
		rename string
	}
	var all []rawSeg
	var cur *rawSeg

	flush := func() {
		if cur != nil {
			if cur.seg.Segment == "" {
				if cur.rename != "" {
					cur.seg.Segment = cur.rename
				} else {
					cur.seg.Segment = cur.seg.Interface
				}
			}
			// Оставляем активные (не down) AccessPoint и Bridge-сегменты с mac access-list.
			if !cur.isDown && (cur.isAP || cur.hasACL) {
				all = append(all, *cur)
			}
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
			} else if len(f) >= 2 && f[0] == "interface" {
				ifc := f[1]
				isAP := strings.Contains(ifc, "AccessPoint")
				isBridge := strings.HasPrefix(ifc, "Bridge")
				if isAP || isBridge {
					seg := ""
					if strings.HasSuffix(ifc, "AccessPoint0") || ifc == "Bridge0" {
						seg = "Основной"
					} else if strings.HasSuffix(ifc, "AccessPoint1") || ifc == "Bridge1" {
						seg = "Гости"
					}
					cur = &rawSeg{
						seg:  WifiACLSegment{Interface: ifc, Segment: seg, Mode: ACLNone},
						isAP: isAP,
					}
				}
			}
			continue
		}
		if cur == nil || len(f) == 0 {
			continue
		}
		switch {
		case f[0] == "down":
			cur.isDown = true
		case f[0] == "up":
			cur.isDown = false
		case f[0] == "rename" && len(f) >= 2:
			cur.rename = f[1]
		case f[0] == "description" && len(f) >= 2:
			cur.seg.Segment = strings.Trim(strings.Join(f[1:], " "), `"`)
		case len(f) >= 4 && f[0] == "mac" && f[1] == "access-list" && f[2] == "type":
			cur.hasACL = true
			switch f[3] {
			case "white":
				cur.seg.Mode = ACLWhite
			case "black":
				cur.seg.Mode = ACLBlack
			default:
				cur.seg.Mode = ACLNone
			}
		case len(f) >= 4 && f[0] == "mac" && f[1] == "access-list" && f[2] == "address":
			cur.hasACL = true
			mac := strings.ToLower(f[3])
			cur.seg.Entries = append(cur.seg.Entries, WifiACLEntry{MAC: mac})
		}
	}
	flush()

	out := make([]WifiACLSegment, 0, len(all))
	for _, r := range all {
		for j := range r.seg.Entries {
			if n, ok := known[r.seg.Entries[j].MAC]; ok {
				r.seg.Entries[j].Name = n
			}
		}
		out = append(out, r.seg)
	}
	return out
}

// SetWifiACLModeCmds переключает режим блокировки (none / white / black) на интерфейсе.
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

// WifiACLMACCmds добавляет (add=true) или удаляет (add=false) MAC из списка доступа интерфейса.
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
