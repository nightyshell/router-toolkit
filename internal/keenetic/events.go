package keenetic

import (
	"regexp"
	"strings"
)

// Какие записи журнала считаем важными для обычного пользователя. Формат строк журнала на KeenOS 5
// известен только по ParseLog («метка_времени уровень текст»), поэтому фильтр — по ключевым словам.
var importantRe = regexp.MustCompile(`(?i)(\berror\b|\bfail(ed|ure|s)?\b|\bwarn(ing)?\b|\bcritical\b|\bpanic\b|i/o error|\bfsck\b|ext[234]-fs|corrupt|link (is )?(up|down)|\bdisconnect|\breboot|restart|out of memory|\boom\b|low memory|no space left|read-only|new firmware|firmware.*updat|updat.*firmware|\bconnected\b|authenticat|\bdenied\b|usb.*(attach|detach|disconnect|reset)|ppp|dhcp.*(lease|fail))`)

var noiseRe = regexp.MustCompile(`(?i)(ntp|cloud|cwmp|igmp|mdns|ssdp|upnp.*(added|deleted)|session closed|session opened|logged in)`)

// Important выбирает последние max важных записей; одинаковые подряд склеиваются «(×N)».
func Important(lines []string, max int) []string {
	var out []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" || !importantRe.MatchString(l) || noiseRe.MatchString(l) {
			continue
		}
		if n := len(out); n > 0 && stripTime(out[n-1]) == stripTime(l) {
			continue
		}
		out = append(out, l)
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

var timeRe = regexp.MustCompile(`\d{1,4}[-:/.]\d{1,2}[-:/.]\d{1,4}(?:[ T]\d{1,2}:\d{2}:\d{2}(?:\.\d+)?)?|\d{1,2}:\d{2}:\d{2}`)

// stripTime убирает метки времени, чтобы одинаковые подряд записи считались повтором.
func stripTime(s string) string { return timeRe.ReplaceAllString(s, "") }
