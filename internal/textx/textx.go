// Package textx: безопасная работа с текстом для терминала и Telegram.
// Все обрезки — по границам рун (никогда не режем UTF-8 посередине).
package textx

import (
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// ValidUTF8 заменяет невалидные байты (в т.ч. «половинки» рун после Backspace по байтам).
func ValidUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "")
}

// ApplyBackspaces применяет символы Backspace (0x08) и DEL (0x7f) из строки ввода:
// каждый удаляет предыдущую РУНУ (а не байт). Терминал в каноническом режиме обычно
// делает это сам, но если управляющий символ дошёл до программы — обрабатываем его.
func ApplyBackspaces(s string) string {
	if !strings.ContainsAny(s, "\x08\x7f") {
		return s
	}
	var out []rune
	for _, r := range s {
		if r == 0x08 || r == 0x7f {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

var escRe = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-Z\\-_])`)

// StripEscapes убирает ANSI/VT escape-последовательности (стрелки, ответы терминала и т.п.).
func StripEscapes(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	return escRe.ReplaceAllString(s, "")
}

// StripControls убирает управляющие символы (кроме \n, \t), BOM и невалидный UTF-8.
func StripControls(s string) string {
	s = strings.TrimPrefix(s, "\ufeff")
	s = ValidUTF8(s)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == '\ufeff' || r == '\u200b' {
			return -1
		}
		return r
	}, s)
}

// CleanLine — нормализация строки ввода: backspace, управляющие, BOM, пробелы по краям.
func CleanLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	s = ApplyBackspaces(s)
	s = StripEscapes(s)
	s = StripControls(s)
	return strings.TrimSpace(s)
}

// Runes — число рун.
func Runes(s string) int { return utf8.RuneCountInString(s) }

// TruncRunes обрезает до max рун (включая многоточие), по границе рун.
func TruncRunes(s string, max int) string {
	if max <= 0 || Runes(s) <= max {
		return s
	}
	rs := []rune(s)
	if max == 1 {
		return "…"
	}
	return strings.TrimRight(string(rs[:max-1]), " ") + "…"
}

// TruncBytes обрезает строку так, чтобы результат (без суффикса) был ≤ max байт и не рвал UTF-8.
func TruncBytes(s string, max int, suffix string) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// Paginate делит текст на страницы: не более maxRunes рун и maxLines строк на страницу,
// разбивка по строкам; слишком длинная строка режется по рунам. Пустой текст → одна пустая страница.
func Paginate(s string, maxRunes, maxLines int) []string {
	if maxRunes <= 0 {
		maxRunes = 3500
	}
	if maxLines <= 0 {
		maxLines = 60
	}
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return []string{""}
	}
	var pages []string
	var cur []string
	curRunes := 0
	flush := func() {
		if len(cur) > 0 {
			pages = append(pages, strings.Join(cur, "\n"))
			cur, curRunes = nil, 0
		}
	}
	for _, line := range strings.Split(s, "\n") {
		// длинная строка: режем на куски
		for Runes(line) > maxRunes {
			flush()
			rs := []rune(line)
			pages = append(pages, string(rs[:maxRunes]))
			line = string(rs[maxRunes:])
		}
		lr := Runes(line)
		add := lr
		if len(cur) > 0 {
			add++ // перевод строки
		}
		if len(cur) > 0 && (curRunes+add > maxRunes || len(cur) >= maxLines) {
			flush()
			add = lr
		}
		cur = append(cur, line)
		curRunes += add
	}
	flush()
	return pages
}

var strayRe = regexp.MustCompile(`\[(?:[0-9;]*[Km])`)

// CleanCLI чистит вывод ndmc/CLI: ESC-последовательности (в т.ч. «\x1b[K»), «\r», а также
// «осиротевшие» хвосты вида «[K» / «[0m», которые остаются, если ESC потерялся по дороге.
func CleanCLI(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = StripEscapes(s)
	s = strayRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", "")
	return strings.TrimSpace(StripControls(s))
}

// CopyTextMax — лимит Telegram на copy_text.text (1–256 символов).
const CopyTextMax = 256

// CopyTextSafe — s, если годится для кнопки copy_text (1–256 символов, считаем и в рунах, и в UTF-16); иначе "".
func CopyTextSafe(s string) string {
	if s == "" || len(utf16.Encode([]rune(s))) > CopyTextMax || utf8.RuneCountInString(s) > CopyTextMax {
		return ""
	}
	return s
}

var pathRe = regexp.MustCompile(`(^|[\s(«"'=:\[,])(/[A-Za-z0-9_.][^\s«»"'()<>\[\],;]*)`)

// HTMLPaths экранирует простой текст для parse_mode=HTML и оборачивает пути Unix (/opt, /tmp/mnt/…, /dev/sda1)
// в <code>: иначе Telegram делает из «/opt» синюю команду бота, а нажатие на неё — ошибка.
func HTMLPaths(plain string) string {
	var b strings.Builder
	last := 0
	for _, m := range pathRe.FindAllStringSubmatchIndex(plain, -1) {
		s, e := m[4], m[5]
		for e > s+1 && strings.ContainsRune(".:!?…", rune(plain[e-1])) {
			e--
		}
		b.WriteString(html.EscapeString(plain[last:s]))
		b.WriteString("<code>" + html.EscapeString(plain[s:e]) + "</code>")
		last = e
	}
	b.WriteString(html.EscapeString(plain[last:]))
	return b.String()
}

// HasPath — в простом тексте есть путь, который Telegram сделал бы командой.
func HasPath(plain string) bool { return pathRe.MatchString(plain) }
