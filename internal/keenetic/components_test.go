package keenetic

import (
	"strings"
	"testing"
)

const componentsSample = `{
  "component": {
    "acl": {
      "description": {"EN": "Folder permissions control", "RU": "Контроль доступа к папкам"},
      "details": {"RU": "длинное"},
      "group": "Storage",
      "installed": "5.01.C.10.0-0",
      "queued": false,
      "size": 26253,
      "version": "5.01.C.10.0-0",
      "script": [{"mode": "router", "script": "interface WifiMaster0\n    up\n!"}]
    },
    "base": {
      "description": {"EN": "KeeneticOS platform", "RU": "Платформа KeeneticOS"},
      "installed": "5.01.C.10.0-0",
      "queued": false,
      "size": 9206577,
      "version": "5.01.C.10.0-0"
    },
    "chilli": {
      "description": {"EN": "Captive portal", "RU": "Captive portal"},
      "group": "Applications",
      "queued": false,
      "size": 268676,
      "version": "1.6-2"
    }
  }
}`

func TestFormatComponentsCompact(t *testing.T) {
	s := FormatComponents([]byte(componentsSample), 0)
	if strings.Contains(s, "script") || strings.Contains(s, "WifiMaster0") || strings.Contains(s, "длинное") {
		t.Fatalf("скрипты/details утекли:\n%s", s)
	}
	if !strings.Contains(s, "Установленные (2)") || !strings.Contains(s, "Доступные (1)") {
		t.Fatalf("%s", s)
	}
	if !strings.Contains(s, "Контроль доступа к папкам") || !strings.Contains(s, "Платформа KeeneticOS") {
		t.Fatalf("нет RU-описания:\n%s", s)
	}
	if !strings.Contains(s, "chilli") {
		t.Fatalf("нет доступного chilli:\n%s", s)
	}
}
