package tgbot

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	qrcode "github.com/skip2/go-qrcode"
)

// Поделиться Wi-Fi: QR-код картинкой (рисуется на роутере, без внешних сервисов) и профиль .mobileconfig для iPhone.

// qrSize — сторона картинки в пикселях: Telegram пережимает фото, запас нужен, чтобы код читался и после этого.
const qrSize = 640

// WifiQRPNG рисует QR-код подключения к сети (строка WIFI:… из WifiQR).
func WifiQRPNG(ssid, pass string) ([]byte, error) {
	return qrcode.Encode(WifiQR(ssid, pass), qrcode.Medium, qrSize)
}

// wifiField — значение поля WIFI: с экранированием \ ; , : " по описанию формата.
func wifiField(s string) string {
	return strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`).Replace(s)
}

// slug — латинская «безопасная» часть имени для идентификаторов; для кириллицы и прочего — короткий хеш.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || len([]rune(out)) < len([]rune(s))/2 {
		h := sha1.Sum([]byte(s))
		if out != "" {
			out += "-"
		}
		out += hex.EncodeToString(h[:4])
	}
	return out
}

func uuid4() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	x := hex.EncodeToString(b[:])
	return strings.ToUpper(x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:])
}

func xmlEsc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// MobileConfig собирает профиль iOS/iPadOS с одной сетью (полезная нагрузка com.apple.wifi.managed), без подписи.
// enc: WPA (по умолчанию; подходит и для WPA2/WPA3-personal), WPA3 или Any. Возвращает содержимое и имя файла.
func MobileConfig(ssid, pass, enc string) (data []byte, filename string) {
	switch enc {
	case "WPA3", "Any", "WPA2":
	default:
		enc = "WPA"
	}
	id := "rtk.wifi." + slug(ssid)
	name := "Wi-Fi " + ssid
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>AutoJoin</key>
			<true/>
			<key>CaptiveBypass</key>
			<false/>
			<key>EncryptionType</key>
			<string>` + enc + `</string>
			<key>HIDDEN_NETWORK</key>
			<false/>
			<key>IsHotspot</key>
			<false/>
			<key>Password</key>
			<string>` + xmlEsc(pass) + `</string>
			<key>PayloadDescription</key>
			<string>Подключение к сети Wi-Fi</string>
			<key>PayloadDisplayName</key>
			<string>` + xmlEsc(name) + `</string>
			<key>PayloadIdentifier</key>
			<string>` + xmlEsc(id) + `.network</string>
			<key>PayloadType</key>
			<string>com.apple.wifi.managed</string>
			<key>PayloadUUID</key>
			<string>` + uuid4() + `</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>ProxyType</key>
			<string>None</string>
			<key>SSID_STR</key>
			<string>` + xmlEsc(ssid) + `</string>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>Добавляет сеть Wi-Fi «` + xmlEsc(ssid) + `». Больше ничего не меняет.</string>
	<key>PayloadDisplayName</key>
	<string>` + xmlEsc(name) + `</string>
	<key>PayloadIdentifier</key>
	<string>` + xmlEsc(id) + `</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>` + uuid4() + `</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`)
	return []byte(b.String()), fileSafe(ssid) + ".mobileconfig"
}

// fileSafe — имя файла по имени сети: без символов, недопустимых в именах файлов.
func fileSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(s))
	if s == "" {
		return "wifi"
	}
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	return s
}

// secretTTL — через сколько убрать из чата сообщение с паролем (0 = 60 с, <0 = не убирать).
func (b *Bot) secretTTL() time.Duration {
	if b.SecretTTL == 0 {
		return time.Minute
	}
	return b.SecretTTL
}

// sendSecretFile отправляет картинку/файл с паролем, кнопкой «Скрыть сейчас» и удалением через минуту.
// method — sendPhoto или sendDocument. Возвращает id сообщения.
func (b *Bot) sendSecretFile(ctx context.Context, chat int64, method, field, filename, ctype string, data []byte, caption string) (int64, error) {
	v := url.Values{
		"chat_id": {strconv.FormatInt(chat, 10)}, "caption": {prepText(caption)}, "parse_mode": {"HTML"},
		"reply_markup": {markup([][]button{{{"🙈 Скрыть сейчас", "dm:"}}})},
	}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := b.apiFile(ctx, method, v, field, filename, ctype, data, &m); err != nil {
		return 0, err
	}
	if m.MessageID == 0 {
		m.MessageID = noID
	}
	if ttl := b.secretTTL(); ttl > 0 && m.MessageID > 0 {
		id := m.MessageID
		time.AfterFunc(ttl, func() { defer safe.Recover("tgbot/wifishare"); b.deleteMsg(context.Background(), chat, id) })
	}
	return m.MessageID, nil
}

func (b *Bot) sendWifiQR(ctx context.Context, chat int64, ssid, pass string) error {
	png, err := WifiQRPNG(ssid, pass)
	if err != nil {
		return err
	}
	cap := fmt.Sprintf("📷 Сеть: <b>%s</b>\nПароль: <tg-spoiler>%s</tg-spoiler>\n\nОткройте камеру телефона и наведите на код — телефон предложит подключиться.\n⏳ Удалю это сообщение через минуту.", htmlEsc(ssid), htmlEsc(pass))
	_, err = b.sendSecretFile(ctx, chat, "sendPhoto", "photo", "wifi-qr.png", "image/png", png, cap)
	return err
}

func (b *Bot) sendWifiProfile(ctx context.Context, chat int64, ssid, pass string) error {
	data, name := MobileConfig(ssid, pass, "WPA")
	cap := fmt.Sprintf("📱 Профиль Wi-Fi «%s» для iPhone и iPad.\n\nКак поставить: нажмите на файл, затем «Установить» (iPhone откроет Настройки → «Профиль загружен» → Установить, потребуется код-пароль телефона). "+
		"Профиль только добавляет эту сеть и ничего больше не меняет.\nУдалить: Настройки → Основные → VPN и управление устройством → профиль → «Удалить профиль».\n⏳ Пароль лежит внутри файла, поэтому сообщение исчезнет через минуту.", htmlEsc(ssid))
	_, err := b.sendSecretFile(ctx, chat, "sendDocument", "document", name, "application/x-apple-aspen-config", data, cap)
	return err
}
