package selfupdate

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/nightyshell/router-toolkit/internal/config"
)

// Каналы обновлений.
const (
	ChannelMain = "main" // только обычные релизы; пока их нет — новейший предрелиз
	ChannelDev  = "dev"  // предрелизы и релизы, побеждает новейшая версия
	ChannelKey  = "update.channel"
)

const releasePageSize = 20

// NormalizeChannel: пустое или неизвестное значение (старые установки) — main.
func NormalizeChannel(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), ChannelDev) {
		return ChannelDev
	}
	return ChannelMain
}

var channelMu sync.Mutex

// Channel читает канал из файла конфигурации, чтобы изменение из CLI сразу видел работающий демон.
// Только чтение: на флеш ничего не пишется.
func Channel(c *config.Config) string {
	if c == nil {
		return ChannelMain
	}
	if c.Path != "" {
		if disk, err := config.Load(c.Path); err == nil {
			return NormalizeChannel(disk.Str(ChannelKey, ChannelMain))
		}
	}
	return NormalizeChannel(c.Str(ChannelKey, ChannelMain))
}

// SetChannel сохраняет канал в rtk.conf только при изменении. changed — была ли запись.
func SetChannel(c *config.Config, ch string) (changed bool, err error) {
	ch = strings.ToLower(strings.TrimSpace(ch))
	if ch != ChannelMain && ch != ChannelDev {
		return false, fmt.Errorf("неизвестный канал %q: укажите main или dev", ch)
	}
	if c == nil {
		return false, errors.New("нет конфигурации")
	}
	channelMu.Lock()
	defer channelMu.Unlock()
	if Channel(c) == ch {
		return false, nil
	}
	if c.Path == "" {
		c.Set(ChannelKey, ch)
		return true, nil
	}
	if err := c.Update(map[string]string{ChannelKey: ch}); err != nil {
		return false, err
	}
	return true, nil
}

// DescribeChannel — короткое описание канала для пользователя.
func DescribeChannel(ch string) string {
	if NormalizeChannel(ch) == ChannelDev {
		return "dev — тестовые сборки"
	}
	return "main — стабильные версии"
}

// compareSuffix сравнивает суффиксы предрелизов; выпуск без суффикса новее предрелиза.
func compareSuffix(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	split := func(s string) []string {
		var out []string
		start := -1
		kind := 0
		for i, r := range s {
			k := 1
			if unicode.IsDigit(r) {
				k = 2
			} else if r == '.' || r == '-' {
				k = 0
			}
			if start >= 0 && k != kind {
				out = append(out, s[start:i])
				start = -1
			}
			if k != 0 && start < 0 {
				start = i
			}
			kind = k
		}
		if start >= 0 {
			out = append(out, s[start:])
		}
		return out
	}
	x, y := split(a), split(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		nx, ex := strconv.Atoi(x[i])
		ny, ey := strconv.Atoi(y[i])
		if ex == nil && ey == nil {
			if nx != ny {
				if nx > ny {
					return 1
				}
				return -1
			}
			continue
		}
		if x[i] > y[i] {
			return 1
		}
		return -1
	}
	switch {
	case len(x) > len(y):
		return 1
	case len(x) < len(y):
		return -1
	}
	return 0
}

// better — a новее b как кандидат на обновление.
func better(a, b Release) bool {
	x, sx, okx := parseVer(a.Tag)
	y, sy, oky := parseVer(b.Tag)
	if !okx {
		return false
	}
	if !oky {
		return true
	}
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			return p > q
		}
	}
	if c := compareSuffix(sx, sy); c != 0 {
		return c > 0
	}
	// Одинаковые теги по версии: обычный релиз предпочтительнее предрелиза.
	return !a.Prerelease && b.Prerelease
}

type selector struct {
	stable, any       Release
	hasStable, hasAny bool
}

func (s *selector) add(r Release) {
	if r.Tag == "" {
		return
	}
	if !s.hasAny || better(r, s.any) {
		s.any, s.hasAny = r, true
	}
	if !r.Prerelease && (!s.hasStable || better(r, s.stable)) {
		s.stable, s.hasStable = r, true
	}
}

func (s *selector) result(ch string) (Release, bool) {
	if NormalizeChannel(ch) == ChannelMain {
		if s.hasStable {
			return s.stable, true
		}
		if s.hasAny {
			r := s.any
			r.Fallback = true
			return r, true
		}
		return Release{}, false
	}
	return s.any, s.hasAny
}

// Select выбирает релиз для канала.
func Select(list []Release, ch string) (Release, bool) {
	var s selector
	for _, r := range list {
		s.add(r)
	}
	return s.result(ch)
}

// readPage читает страницу релизов по одному элементу, чтобы не держать весь ответ в памяти.
func readPage(r io.Reader, s *selector, seen map[string]bool) (count, fresh int, err error) {
	d := json.NewDecoder(io.LimitReader(r, 8<<20))
	t, err := d.Token()
	if err != nil {
		return 0, 0, err
	}
	if t == nil {
		return 0, 0, nil
	}
	if delim, ok := t.(json.Delim); !ok || delim != '[' {
		return 0, 0, errors.New("неожиданный ответ GitHub")
	}
	for d.More() {
		var x struct {
			Tag   string `json:"tag_name"`
			Body  string `json:"body"`
			Draft bool   `json:"draft"`
			Pre   bool   `json:"prerelease"`
		}
		if err := d.Decode(&x); err != nil {
			return count, fresh, err
		}
		count++
		if x.Draft || x.Tag == "" {
			continue
		}
		if !seen[x.Tag] {
			seen[x.Tag] = true
			fresh++
		}
		s.add(Release{Tag: x.Tag, Notes: x.Body, Prerelease: x.Pre})
	}
	if _, err := d.Token(); err != nil {
		return count, fresh, err
	}
	return count, fresh, nil
}

// Latest — новейший релиз канала по умолчанию (main).
func Latest(ctx context.Context, hc *http.Client, repo string) (Release, error) {
	return LatestChannel(ctx, hc, repo, ChannelMain)
}

// LatestChannel — новейший релиз выбранного канала. Запасной путь — страница релизов.
func LatestChannel(ctx context.Context, hc *http.Client, repo, ch string) (Release, error) {
	var api selector
	seen := map[string]bool{}
	var err error
	apiOK := true
	for page := 1; ; page++ {
		url := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", APIBase, repo, releasePageSize)
		if page > 1 {
			url += "&page=" + strconv.Itoa(page)
		}
		var resp *http.Response
		resp, err = get(ctx, hc, url)
		if err != nil {
			apiOK = false
			break
		}
		count, fresh, derr := readPage(resp.Body, &api, seen)
		resp.Body.Close()
		if derr != nil {
			apiOK = false
			break
		}
		if count < releasePageSize || fresh == 0 || page >= 10 {
			break
		}
	}
	if apiOK {
		if r, ok := api.result(ch); ok {
			return r, nil
		}
	}

	// лимит API (60 запросов в час с адреса) — берём страницу релизов
	resp, err2 := get(ctx, hc, SiteBase+"/"+repo+"/releases.atom")
	if err2 != nil {
		resp, err2 = get(ctx, hc, SiteBase+"/"+repo+"/releases")
	}
	if err2 != nil {
		if err != nil {
			return Release{}, err
		}
		return Release{}, err2
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var web selector
	var feed struct {
		Entries []struct {
			Links []struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if xml.Unmarshal(b, &feed) == nil && len(feed.Entries) > 0 {
		for _, e := range feed.Entries {
			for _, l := range e.Links {
				if m := tagRe.FindStringSubmatch(l.Href); m != nil {
					web.add(Release{Tag: m[1], Prerelease: strings.Contains(m[1], "-")})
				}
			}
		}
	} else {
		for _, m := range tagRe.FindAllSubmatch(b, -1) {
			tag := string(m[1])
			web.add(Release{Tag: tag, Prerelease: strings.Contains(tag, "-")})
		}
	}
	if r, ok := web.result(ch); ok {
		return r, nil
	}
	return Release{}, errors.New("не удалось узнать новейшую версию")
}
