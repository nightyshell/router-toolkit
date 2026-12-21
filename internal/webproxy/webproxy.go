// Package webproxy — маленький обратный прокси для публикации веб-интерфейсов (роутера и приложений Entware)
// через туннель. Зачем он нужен (выяснено на KeenOS 5.1.10):
//   - веб-сервер Keenetic отвечает «403 Forbidden, X-Detail: insufficient security level» на запросы с
//     127.0.0.1 и с адреса WAN; на адрес домашней сети (Bridge0, например 192.168.10.1:80) — 200. Поэтому
//     туннель должен смотреть не на 127.0.0.1:80, а на LAN-адрес роутера; прокси сам находит рабочий адрес;
//   - прокси убирает заголовки, по которым видно «внешний» запрос (X-Forwarded-*, Forwarded, CF-*), подменяет
//     Host, правит Location и Set-Cookie (Domain), пропускает WebSocket и потоковые ответы;
//   - перед веб-интерфейсом стоит ключ доступа: без ключа в ссылке (?k=…) прокси отвечает 401, ничего не
//     передавая дальше. Ключ случайный, после первого входа запоминается cookie.
package webproxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cookieName = "rtk_gate"

// Proxy — запущенный прокси.
type Proxy struct {
	Port   int    // локальный порт 127.0.0.1:<Port>, на него смотрит туннель
	Target string // host:port, куда пересылаем
	Key    string // ключ доступа; пусто — без ключа

	ln   net.Listener
	srv  *http.Server
	once sync.Once
}

// RandomKey — 128 бит случайности, hex.
func RandomKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// Start запускает прокси на случайном локальном порту. key == "" — без проверки ключа.
func Start(target, key string) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &Proxy{Port: ln.Addr().(*net.TCPAddr).Port, Target: target, Key: key, ln: ln}
	p.srv = &http.Server{
		Handler:           p.handler(),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go p.srv.Serve(ln)
	return p, nil
}

// Close останавливает прокси (повторный вызов безопасен).
func (p *Proxy) Close() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		if p.srv != nil {
			p.srv.Close()
		}
	})
}

// AccessURL — ссылка для пользователя: адрес туннеля + ключ.
func (p *Proxy) AccessURL(base string) string {
	if p == nil || p.Key == "" {
		return base
	}
	return strings.TrimRight(base, "/") + "/?k=" + p.Key
}

// stripped — заголовки, которые не должны попасть к веб-серверу.
var stripped = []string{
	"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-Port", "X-Forwarded-Server",
	"X-Real-Ip", "Forwarded", "True-Client-Ip", "Via", "Cdn-Loop", "X-Request-Id", "X-Original-Forwarded-For",
}

func (p *Proxy) handler() http.Handler {
	target := &url.URL{Scheme: "http", Host: p.Target}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			pub := pr.In.Host
			out.URL.Scheme, out.URL.Host = target.Scheme, target.Host
			out.Host = target.Host
			for _, h := range stripped {
				out.Header.Del(h)
			}
			for k := range out.Header {
				if strings.HasPrefix(strings.ToLower(k), "cf-") || strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
					out.Header.Del(k)
				}
			}
			// Origin/Referer указывают на публичный адрес — веб-интерфейс ждёт свой
			for _, h := range []string{"Origin", "Referer"} {
				if v := out.Header.Get(h); v != "" {
					if u, err := url.Parse(v); err == nil && u.Host == pub {
						u.Scheme, u.Host = target.Scheme, target.Host
						out.Header.Set(h, u.String())
					}
				}
			}
			dropGateCookie(out)
		},
		FlushInterval: -1, // потоковые ответы и long-polling не буферизуем
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				resp.Header.Set("Location", RewriteLocation(loc, p.Target))
			}
			if cs := resp.Header.Values("Set-Cookie"); len(cs) > 0 {
				resp.Header.Del("Set-Cookie")
				for _, c := range cs {
					resp.Header.Add("Set-Cookie", RewriteSetCookie(c))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "Приложение за туннелем не отвечает: "+err.Error(), http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.Key != "" && !p.authorize(w, r) {
			return
		}
		if !fixLength(w, r) {
			return
		}
		rp.ServeHTTP(w, r)
	})
}

// authorize проверяет ключ: cookie или ?k=. Ключ из ссылки превращается в cookie и убирается из адреса.
func (p *Proxy) authorize(w http.ResponseWriter, r *http.Request) bool {
	if c, err := r.Cookie(cookieName); err == nil && eq(c.Value, p.Key) {
		return true
	}
	if k := r.URL.Query().Get("k"); k != "" && eq(k, p.Key) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: p.Key, Path: "/", HttpOnly: true,
			Secure: r.Header.Get("X-Forwarded-Proto") == "https" || r.TLS != nil, SameSite: http.SameSiteLaxMode})
		q := r.URL.Query()
		q.Del("k")
		u := *r.URL
		u.RawQuery = q.Encode()
		dest := u.RequestURI()
		if dest == "" {
			dest = "/"
		}
		http.Redirect(w, r, dest, http.StatusFound)
		return false
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	fmt.Fprintln(w, "Нужна ссылка с ключом доступа.\nОткройте точно ту ссылку, которую прислал бот (она заканчивается на ?k=…).")
	return false
}

func eq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// dropGateCookie убирает наш cookie из запроса к приложению (остальные cookie — как есть).
func dropGateCookie(r *http.Request) {
	cs := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cs {
		if c.Name != cookieName {
			r.AddCookie(c)
		}
	}
}

// RewriteLocation: абсолютные адреса самого приложения → относительные (чтобы остаться на публичном адресе).
func RewriteLocation(loc, target string) string {
	u, err := url.Parse(loc)
	if err != nil || u.Host == "" {
		return loc
	}
	h := u.Host
	if h == target || strings.TrimSuffix(h, ":80") == strings.TrimSuffix(target, ":80") || isLocalHost(u.Hostname()) {
		u.Scheme, u.Host = "", ""
		if s := u.String(); s != "" {
			return s
		}
		return "/"
	}
	return loc
}

func isLocalHost(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".local") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// RewriteSetCookie убирает Domain= (cookie должна принадлежать публичному адресу).
func RewriteSetCookie(c string) string {
	parts := strings.Split(c, ";")
	out := parts[:0]
	for i, p := range parts {
		if i > 0 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), "domain=") {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";")
}

// FindTarget подбирает адрес, на котором приложение реально отвечает: сначала 127.0.0.1, затем адреса
// интерфейсов роутера (у веб-интерфейса Keenetic 127.0.0.1 даёт 403, а адрес домашней сети — 200).
// Ответ 403 считается «не тот адрес», но если ничего лучше нет — берётся он.
func FindTarget(ctx context.Context, port int) (string, error) {
	return FindTargetPrefer(ctx, port, "")
}

// FindTargetPrefer — как FindTarget, но первым пробует prefer (адрес, к которому приложение привязано,
// например bind веб-панели z2k). 0.0.0.0/:: и пустое значение игнорируются.
func FindTargetPrefer(ctx context.Context, port int, prefer string) (string, error) {
	cands := []string{"127.0.0.1"}
	if ip := net.ParseIP(prefer); ip != nil && !ip.IsUnspecified() {
		cands = []string{ip.String(), "127.0.0.1"}
	}
	if as, err := net.InterfaceAddrs(); err == nil {
		var lan, other []string
		for _, a := range as {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() {
				continue
			}
			if ipn.IP.IsPrivate() {
				lan = append(lan, ipn.IP.String())
			} else {
				other = append(other, ipn.IP.String())
			}
		}
		cands = append(append(cands, lan...), other...)
	}
	fallback := ""
	hc := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, ip := range cands {
		addr := net.JoinHostPort(ip, strconv.Itoa(port))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
		resp, err := hc.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			return addr, nil
		}
		if fallback == "" {
			fallback = addr
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", errors.New("приложение не отвечает ни на 127.0.0.1, ни на адресах роутера (порт " + strconv.Itoa(port) + ")")
}

// MaxBufferedBody — предел тела запроса неизвестной длины, которое прокси соберёт целиком.
const MaxBufferedBody = 16 << 20

// fixLength: тело без Content-Length (chunked от туннеля) уходит к приложению тоже chunked, а lighttpd
// (веб-панель z2k) на такой POST отвечает 411 Length Required. Такие тела собираем и шлём с длиной.
func fixLength(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength >= 0 || r.Body == nil || r.Body == http.NoBody {
		return true
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, MaxBufferedBody+1))
	r.Body.Close()
	if err != nil {
		http.Error(w, "не удалось прочитать тело запроса", http.StatusBadRequest)
		return false
	}
	if len(b) > MaxBufferedBody {
		http.Error(w, "слишком большое тело запроса", http.StatusRequestEntityTooLarge)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.TransferEncoding = nil
	return true
}
