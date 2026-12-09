package tgbot

import (
	"bytes"
	"encoding/xml"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// decodeQR читает QR-код из PNG (декодер — только для тестов).
func decodeQR(t *testing.T, data []byte) string {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		t.Fatalf("QR не читается: %v", err)
	}
	return res.GetText()
}

func TestWifiQRPNGRoundTrip(t *testing.T) {
	for _, c := range []struct{ ssid, pass, want string }{
		{"Home", "s3cret;pass", `WIFI:T:WPA;S:Home;P:s3cret\;pass;;`},
		{`a\b;c,d:e"f`, `p\;,:"x1234`, `WIFI:T:WPA;S:a\\b\;c\,d\:e\"f;P:p\\\;\,\:\"x1234;;`},
		{"Кафе 5G", "12345678", "WIFI:T:WPA;S:Кафе 5G;P:12345678;;"},
	} {
		png, err := WifiQRPNG(c.ssid, c.pass)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeQR(t, png); got != c.want {
			t.Errorf("ssid %q: прочитано %q, ждали %q", c.ssid, got, c.want)
		}
		if WifiQR(c.ssid, c.pass) != c.want {
			t.Errorf("WifiQR(%q) = %q", c.ssid, WifiQR(c.ssid, c.pass))
		}
	}
}

// plistNode — разбор plist ровно настолько, чтобы проверить ключи и значения.
type plistNode struct {
	XMLName xml.Name
	Nodes   []plistNode `xml:",any"`
	Text    string      `xml:",chardata"`
}

// toMap превращает <dict> в map: значение — строка, true/false, число, массив словарей или словарь.
func toMap(t *testing.T, d plistNode) map[string]any {
	t.Helper()
	m := map[string]any{}
	n := d.Nodes
	for i := 0; i+1 < len(n); i += 2 {
		if n[i].XMLName.Local != "key" {
			t.Fatalf("ожидался key, а не %s", n[i].XMLName.Local)
		}
		k, v := strings.TrimSpace(n[i].Text), n[i+1]
		switch v.XMLName.Local {
		case "string":
			m[k] = v.Text
		case "integer":
			m[k] = strings.TrimSpace(v.Text)
		case "true":
			m[k] = true
		case "false":
			m[k] = false
		case "dict":
			m[k] = toMap(t, v)
		case "array":
			var arr []map[string]any
			for _, x := range v.Nodes {
				arr = append(arr, toMap(t, x))
			}
			m[k] = arr
		default:
			t.Fatalf("неизвестный тип %s", v.XMLName.Local)
		}
	}
	return m
}

func parsePlist(t *testing.T, data []byte) map[string]any {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	dec.Entity = xml.HTMLEntity
	var root plistNode
	for {
		var err error
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist не разбирается: %v", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "plist" {
			if err := dec.DecodeElement(&root, &se); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(root.Nodes) != 1 || root.Nodes[0].XMLName.Local != "dict" {
		t.Fatalf("в plist должен быть один dict: %+v", root)
	}
	return toMap(t, root.Nodes[0])
}

func TestMobileConfig(t *testing.T) {
	ssid, pass := `Дом & <Wi-Fi> "5G"`, `p&ss<w>rd"'1;`
	data, name := MobileConfig(ssid, pass, "WPA")
	if name != `Дом & _Wi-Fi_ _5G_.mobileconfig` {
		t.Fatalf("имя файла: %q", name)
	}
	top := parsePlist(t, data)
	if top["PayloadType"] != "Configuration" || top["PayloadVersion"] != "1" || top["PayloadRemovalDisallowed"] != false {
		t.Fatalf("%v", top)
	}
	if top["PayloadDisplayName"] != "Wi-Fi "+ssid {
		t.Fatalf("%v", top["PayloadDisplayName"])
	}
	id, _ := top["PayloadIdentifier"].(string)
	if !strings.HasPrefix(id, "rtk.wifi.") || strings.ContainsAny(id, " &<>\"'") || strings.ContainsFunc(id, func(r rune) bool { return r > 127 }) {
		t.Fatalf("идентификатор: %q", id)
	}
	pl := top["PayloadContent"].([]map[string]any)
	if len(pl) != 1 {
		t.Fatalf("должна быть одна полезная нагрузка: %v", pl)
	}
	w := pl[0]
	if w["PayloadType"] != "com.apple.wifi.managed" || w["SSID_STR"] != ssid || w["Password"] != pass ||
		w["EncryptionType"] != "WPA" || w["AutoJoin"] != true || w["HIDDEN_NETWORK"] != false {
		t.Fatalf("%v", w)
	}
	if u1, u2 := top["PayloadUUID"].(string), w["PayloadUUID"].(string); len(u1) != 36 || len(u2) != 36 || u1 == u2 {
		t.Fatalf("UUID: %q %q", u1, u2)
	}
	// каждый вызов — новые UUID
	data2, _ := MobileConfig(ssid, pass, "WPA")
	if bytes.Equal(data, data2) {
		t.Fatal("UUID должны быть уникальными")
	}
	// WPA3 и запасной вариант
	d3, _ := MobileConfig("x", "12345678", "WPA3")
	if parsePlist(t, d3)["PayloadContent"].([]map[string]any)[0]["EncryptionType"] != "WPA3" {
		t.Fatal("WPA3")
	}
	d4, _ := MobileConfig("x", "12345678", "bogus")
	if parsePlist(t, d4)["PayloadContent"].([]map[string]any)[0]["EncryptionType"] != "WPA" {
		t.Fatal("по умолчанию WPA")
	}
	// имя без латиницы → идентификатор из хеша
	if id := slug("Кафе"); id == "" || strings.ContainsFunc(id, func(r rune) bool { return r > 127 }) {
		t.Fatalf("slug: %q", id)
	}
}
