// Package tunnel: публикация локального порта в интернет без белого IP.
// Провайдеры (все бесплатные; ограничения — docs/ARCHITECTURE.md). Проверено на роутере (v0.1.7-dev):
//   - localhost.run  — SSH reverse tunnel, клиент OpenSSH (/opt/bin/ssh), домен *.lhr.life ротируется
//   - pinggy         — SSH reverse tunnel на порт 443, бесплатный туннель живёт 60 минут
//   - serveo         — SSH reverse tunnel, keyboard-interactive без ключа, у бесплатного — страница-предупреждение
//   - cloudflared    — Quick Tunnel *.trycloudflare.com, без аккаунта; только --protocol http2 (QUIC режут)
//
// Dropbear dbclient с этими сервисами не работает («Remote closed the connection» — проверено
// с -y -y, с ключом и без): нужен OpenSSH-клиент (opkg install openssh-client). dbclient остаётся
// запасным вариантом на случай, если сервис его когда-нибудь примет.
package tunnel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/cloudpub"
	"github.com/nightyshell/router-toolkit/internal/textx"
)

// Provider — один бесплатный сервис туннелей.
type Provider struct {
	ID          string
	SSH         bool                    // SSH reverse tunnel: клиент выбирается сам (OpenSSH, затем dbclient)
	Binary      string                  // внешняя программа (для не-SSH провайдеров)
	Args        func(port int) []string // аргументы Binary (не-SSH)
	Remote      func(port int) (host string, sshPort int, fwd string, kbd bool)
	URLExpr     *regexp.Regexp
	Skip        *regexp.Regexp // URL-ы из вывода, которые не являются адресом туннеля (дашборды, API)
	Ready       *regexp.Regexp // строка готовности после URL (cloudflared: соединение с edge); nil = готов сразу
	Limits      string
	Attempts    int           // сколько раз перезапускать клиента, если он не вышел на связь (0/1 = один раз)
	AttemptWait time.Duration // сколько ждать готовности в одной попытке при Attempts > 1
	Hint        string        // что сказать пользователю, если туннель «мёртвый»

	Identity  string      // файл SSH-ключа (создаётся при первом запуске): адрес srv.us зависит от ключа
	Native    NativeStart // встроенный клиент на Go вместо внешней программы (localtunnel, bore)
	Strict404 bool        // 404 от сервиса = туннеля нет (у обычного приложения за ключом 404 не бывает)
	Plain     bool        // трафик до сервиса идёт без шифрования (http) — сказать об этом в сообщении

	RF      bool                            // сервис в России: ссылки открываются из РФ без VPN (CloudPub)
	Label   string                          // имя для пользователя (пусто = ID)
	Env     func() []string                 // окружение внешней программы (nil = как у rtk)
	Prepare func(ctx context.Context) error // перед каждым запуском: скачать клиента, проверить настройку
}

// Name — как показывать провайдера пользователю.
func (p Provider) Name() string {
	if p.Label != "" {
		return p.Label
	}
	return p.ID
}

// CFSubnets — подсети edge Cloudflare Tunnel (порт 7844). На части российских провайдеров соединения
// к ним замирают после ~16–20 КБ (ТСПУ); помогает маршрут этих подсетей через VPN на вышестоящем роутере.
var CFSubnets = []string{"198.41.192.0/24", "198.41.200.0/24"}

// Порядок = приоритет в списке ссылок и при ограничении числа одновременных туннелей (tunnel.max).
// Сначала то, что вероятнее откроется у пользователей в России: SSH-туннели на 443/22 к сервисам на разных
// хостингах (pinggy — Akamai, localhost.run — AWS, serveo — Hetzner), cloudflared последним: Cloudflare чаще
// всего режет ТСПУ. Реальных замеров из РФ у нас нет, поэтому запускаются все, а не один по приоритету.
var Providers = []Provider{
	{
		// CloudPub: серверы в России (Selectel, Москва) — единственный из списка, что открывается из РФ без VPN.
		// Нужен бесплатный аккаунт (токен подключается в боте); клиент clo скачивается при первом запуске.
		// Вывод: «Сервис опубликован: [rtk] http://127.0.0.1:<порт> -> https://<имя>.cloudpub.ru:443/».
		ID: cloudpub.ID, Label: "🇷🇺 CloudPub", RF: true, Binary: cloudpub.BinPath,
		Args: cloudpub.PublishArgs, Env: func() []string { return cloudpub.Env() }, Prepare: cloudpub.Prepare,
		URLExpr: regexp.MustCompile(`https://[a-z0-9-]+\.cloudpub\.ru`),
		Skip:    regexp.MustCompile(`^https://(www\.)?cloudpub\.ru`),
		Limits:  "серверы в России, бесплатно 250 ГБ в месяц",
		Hint:    "Проверьте подключение CloudPub: «🔓 Удалённый доступ» → «⚙️ Настройка доступа» → «🇷🇺 CloudPub».",
	},
	{
		// srv.us: SSH-туннель без регистрации; адрес выводится из публичного ключа, поэтому ключ постоянный
		// (/opt/etc/rtk/srv_ed25519) и ссылка не меняется между перезапусками. Вывод: «1: https://<хеш>.srv.us/, …».
		ID: "srv.us", SSH: true, Identity: SrvKeyPath,
		Remote: func(p int) (string, int, string, bool) {
			return "srv.us", 22, "1:127.0.0.1:" + strconv.Itoa(p), false
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9.-]+\.srv\.us`),
		Skip:    regexp.MustCompile(`^https://(docs\.)?srv\.us`),
		Limits:  "адрес постоянный (выводится из ключа роутера), без регистрации",
	},
	{
		// localtunnel (loca.lt): родной клиент протокола внутри rtk, без Node.js. Страница-напоминание просит
		// «пароль туннеля» — внешний IP роутера, бот показывает его рядом со ссылкой.
		ID: "loca.lt", Native: startLocaltunnel, Strict404: true,
		Limits: "при первом открытии сайт просит «пароль туннеля» (он указан рядом со ссылкой)",
	},
	{
		// bore.pub: родной клиент протокола bore (порт управления 7835). Только http, без шифрования.
		ID: "bore.pub", Native: startBore, Plain: true,
		Limits: "адрес http:// — трафик до сервиса не шифруется",
	},
	{
		ID: "pinggy", SSH: true,
		Remote: func(p int) (string, int, string, bool) {
			return "free.pinggy.io", 443, "0:127.0.0.1:" + strconv.Itoa(p), false
		},
		// Реальный вывод: https://xxxx-1-2-3-4.run.pinggy-free.link и https://xxxx-1-2-3-4.free.pinggy.net
		URLExpr: regexp.MustCompile(`https://[a-z0-9-]+\.[a-z0-9.-]*pinggy[-a-z0-9.]*\.(link|net|io|online)`),
		Skip:    regexp.MustCompile(`^https://(dashboard|www|docs)\.pinggy\.io`),
		Limits:  "бесплатный туннель 60 минут",
	},
	{
		ID: "localhost.run", SSH: true,
		Remote: func(p int) (string, int, string, bool) {
			return "nokey@localhost.run", 22, "80:127.0.0.1:" + strconv.Itoa(p), false
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9.-]+\.lhr\.life|https://[a-z0-9-]+\.localhost\.run`),
		Skip:    regexp.MustCompile(`^https://(admin\.)?localhost\.run`),
		Limits:  "домен меняется регулярно; общий канал",
	},
	{
		ID: "serveo", SSH: true,
		Remote: func(p int) (string, int, string, bool) {
			// Без зарегистрированного ключа serveo пускает только keyboard-interactive (без вопросов).
			return "serveo.net", 22, "80:127.0.0.1:" + strconv.Itoa(p), true
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9-]+\.serveo(usercontent)?\.(com|net)`),
		Skip:    regexp.MustCompile(`^https://(console\.)?serveo\.net`),
		Limits:  "у бесплатного тарифа браузер сначала показывает страницу-предупреждение",
	},
	{
		ID: "cloudflared", Binary: "cloudflared",
		Args: func(p int) []string {
			// http2 + IPv4: QUIC (UDP 7844) у российских провайдеров заблокирован; метрики на случайном порту,
			// чтобы не конфликтовать с уже запущенным cloudflared.
			return []string{"tunnel", "--config", cfConfig(), "--no-autoupdate", "--protocol", "http2", "--edge-ip-version", "4",
				"--metrics", freeAddr(), "--url", "http://127.0.0.1:" + strconv.Itoa(p)}
		},
		URLExpr: regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`),
		Skip:    regexp.MustCompile(`^https://api\.trycloudflare\.com`),
		Ready:   regexp.MustCompile(`Registered tunnel connection`),
		// Первое соединение с edge нередко зависает на TLS (ТСПУ режет часть адресов 198.41.x.x) —
		// новый запуск берёт другие адреса и обычно проходит.
		Attempts: 2, AttemptWait: 25 * time.Second,
		Limits: "временный домен, до 200 одновременных запросов, без SSE",
		Hint: "Если адрес отвечает ошибкой 530 или страница «зависает» — провайдер режет соединения с Cloudflare. " +
			"Помогает маршрут подсетей " + strings.Join(CFSubnets, " и ") + " через VPN на вышестоящем роутере.",
	},
}

// SrvKeyPath — постоянный ключ для srv.us (адрес туннеля выводится из него).
const SrvKeyPath = "/opt/etc/rtk/srv_ed25519"

// Find ищет провайдера по ID.
func Find(id string) (Provider, bool) {
	for _, p := range Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// IDs — список ID провайдеров.
func IDs() []string {
	var r []string
	for _, p := range Providers {
		r = append(r, p.ID)
	}
	return r
}

var lookPath = exec.LookPath

// Command — программа и аргументы для запуска провайдера на этой системе.
func (p Provider) Command(port int) (string, []string, error) {
	if p.Native != nil {
		return "", nil, fmt.Errorf("%s: встроенный клиент, внешней программы нет", p.ID)
	}
	if !p.SSH {
		if _, err := lookPath(p.Binary); err != nil && p.Prepare != nil {
			return "", nil, fmt.Errorf("%s: клиент %s не установлен", p.ID, p.Binary)
		} else if err != nil {
			return "", nil, fmt.Errorf("%s: не найден %s (opkg install %s)", p.ID, p.Binary, p.Binary)
		}
		return p.Binary, p.Args(port), nil
	}
	host, sp, fwd, kbd := p.Remote(port)
	if bin, err := lookPath("ssh"); err == nil && !isDropbear(bin) {
		// Без -N: localhost.run/pinggy/serveo печатают адрес в сессионный канал (проверено с -T).
		a := []string{"-T",
			"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
			"-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=3",
			"-o", "ExitOnForwardFailure=yes", "-o", "ConnectTimeout=20", "-o", "LogLevel=ERROR"}
		if kbd {
			a = append(a, "-o", "PreferredAuthentications=keyboard-interactive", "-o", "PubkeyAuthentication=no")
		} else {
			a = append(a, "-o", "BatchMode=yes")
		}
		if p.Identity != "" {
			if err := EnsureSSHKey(p.Identity); err != nil {
				return "", nil, fmt.Errorf("%s: не удалось создать ключ %s: %w", p.ID, p.Identity, err)
			}
			a = append(a, "-i", p.Identity, "-o", "IdentitiesOnly=yes")
		}
		if sp != 22 {
			a = append(a, "-p", strconv.Itoa(sp))
		}
		return bin, append(a, "-R", fwd, host), nil
	}
	if _, err := lookPath("dbclient"); err == nil {
		a := []string{"-y", "-y", "-N", "-K", "30"}
		if sp != 22 {
			a = append(a, "-p", strconv.Itoa(sp))
		}
		return "dbclient", append(a, "-R", fwd, host), nil
	}
	return "", nil, fmt.Errorf("%s: нужен SSH-клиент (opkg install openssh-client)", p.ID)
}

// HaveOpenSSH — в PATH есть настоящий OpenSSH-клиент (не ссылка на dropbear).
func HaveOpenSSH() bool {
	bin, err := lookPath("ssh")
	return err == nil && !isDropbear(bin)
}

// isDropbear: на Entware ssh бывает ссылкой на dropbear (multi-call), с ним сервисы не работают.
func isDropbear(bin string) bool {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(c, bin, "-V").CombinedOutput()
	return strings.Contains(strings.ToLower(string(out)), "dropbear")
}

// Session — запущенный туннель.
type Session struct {
	Provider string
	Port     int
	URL      string
	Started  time.Time
	Took     time.Duration // от запуска до готовности

	Extra     string // что показать рядом со ссылкой (пароль loca.lt)
	Strict404 bool
	Plain     bool

	stopFn  func()   // встроенный клиент: остановка
	keep    *os.File // открытый stdin SSH-клиента
	metrics string   // адрес /metrics у cloudflared (там же /ready)
	cmd     *exec.Cmd
	done    chan struct{}
	stop    sync.Once
}

// PID — номер процесса клиента (для замера памяти); 0, если процесса нет.
func (s *Session) PID() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// Alive — процесс провайдера ещё работает.
func (s *Session) Alive() bool {
	if s == nil || s.done == nil {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// Stop завершает процесс туннеля (повторный вызов безопасен).
func (s *Session) Stop() {
	if s == nil {
		return
	}
	s.stop.Do(func() {
		if s.stopFn != nil {
			s.stopFn()
		}
		if s.keep != nil {
			s.keep.Close()
		}
		if s.cmd != nil && s.cmd.Process != nil {
			s.cmd.Process.Kill()
		}
		if s.done != nil {
			select {
			case <-s.done:
			case <-time.After(5 * time.Second):
			}
		}
	})
}

// Start запускает провайдера и ждёт публичный URL (и строку готовности, если она у провайдера есть).
// Провайдеры с Attempts > 1 перезапускаются, если за AttemptWait не вышли на связь.
func Start(ctx context.Context, p Provider, port int, wait time.Duration) (*Session, error) {
	if p.Prepare != nil {
		if err := p.Prepare(ctx); err != nil {
			return nil, fmt.Errorf("%s: %w", p.ID, err)
		}
	}
	if p.Native != nil {
		return startNative(ctx, p, port, wait)
	}
	if p.Attempts <= 1 {
		return startOnce(ctx, p, port, wait)
	}
	deadline := time.Now().Add(wait * time.Duration(p.Attempts))
	var err error
	for i := 0; i < p.Attempts; i++ {
		w := p.AttemptWait
		if w <= 0 || w > wait {
			w = wait
		}
		var s *Session
		if s, err = startOnce(ctx, p, port, w); err == nil {
			return s, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
	}
	return nil, err
}

func startOnce(ctx context.Context, p Provider, port int, wait time.Duration) (*Session, error) {
	bin, args, err := p.Command(port)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	if p.Env != nil {
		cmd.Env = p.Env()
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	// SSH-клиент без -N держит сессионный канал: srv.us, localhost.run и serveo закрывают туннель, как только
	// клиент присылает EOF со stdin (а у демона stdin = /dev/null). Поэтому даём ему открытую трубу, которую
	// закроем только при остановке туннеля (pinggy на EOF не обращает внимания, поэтому у него это не проявлялось).
	var keep *os.File
	if p.SSH {
		if r, w, err := os.Pipe(); err == nil {
			cmd.Stdin, keep = r, w
			defer r.Close()
		}
	}
	if err := cmd.Start(); err != nil {
		if keep != nil {
			keep.Close()
		}
		return nil, fmt.Errorf("%s: %w", p.ID, err)
	}
	s := &Session{Provider: p.ID, Port: port, cmd: cmd, Started: time.Now(), done: make(chan struct{}), metrics: metricsOf(args)}
	urlc := make(chan string, 1)
	readyc := make(chan struct{})
	var tailMu sync.Mutex
	var tail []string
	go func() {
		defer safe.Recover("tunnel/tunnel")
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		gotURL, ready := false, false
		for sc.Scan() {
			line := textx.CleanCLI(sc.Text())
			if line == "" {
				continue
			}
			tailMu.Lock()
			if tail = append(tail, line); len(tail) > 8 {
				tail = tail[1:]
			}
			tailMu.Unlock()
			if !gotURL {
				if u := FindURL(p, line); u != "" {
					gotURL = true
					urlc <- u
				}
			}
			if gotURL && !ready && (p.Ready == nil || p.Ready.MatchString(line)) {
				ready = true
				close(readyc)
			}
		}
		io.Copy(io.Discard, pr) // не блокируем процесс, если сканер остановился на длинной строке
	}()
	s.keep = keep
	go func() {
		defer safe.Recover("tunnel/tunnel")
		cmd.Wait()
		if keep != nil {
			keep.Close()
		}
		pw.Close()
		close(s.done)
	}()

	fail := func(err error) (*Session, error) {
		s.Stop()
		tailMu.Lock()
		last := strings.Join(tail, " | ")
		tailMu.Unlock()
		if last != "" {
			err = fmt.Errorf("%w (вывод: %s)", err, textx.TruncRunes(last, 300))
		}
		return nil, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			// второй признак готовности cloudflared — /ready на его metrics (не зависит от формата лога)
			if s.URL != "" && s.metrics != "" && s.EdgeReady(ctx) {
				s.Took = time.Since(s.Started)
				return s, nil
			}
		case u := <-urlc:
			s.URL = u
		case <-readyc:
			readyc = nil
			s.Took = time.Since(s.Started)
			return s, nil
		case <-s.done:
			return fail(fmt.Errorf("%s: клиент завершился, не выдав адрес", p.ID))
		case <-timer.C:
			if s.URL != "" {
				return fail(fmt.Errorf("%s: адрес %s получен, но соединение с сервисом не установилось за %v", p.ID, s.URL, wait))
			}
			return fail(fmt.Errorf("%s: адрес не получен за %v", p.ID, wait))
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}
}

// FindURL ищет в строке вывода адрес туннеля (пропуская ссылки на дашборды/документацию).
func FindURL(p Provider, line string) string {
	for _, u := range p.URLExpr.FindAllString(line, -1) {
		if p.Skip == nil || !p.Skip.MatchString(u) {
			return u
		}
	}
	return ""
}

// ErrDead — туннель поднят, но снаружи не отвечает (Cloudflare 530 и т.п.).
var ErrDead = errors.New("туннель не отвечает снаружи")

// Probe проверяет туннель снаружи: GET по его URL. Возвращает HTTP-код; 530/1033 и сетевые
// ошибки — ErrDead; 502–504 от сервиса туннеля тоже (см. ниже).
func Probe(ctx context.Context, hc *http.Client, url string) (int, error) {
	return probe(ctx, hc, url, false)
}

// Probe проверяет адрес этого туннеля (с учётом особенностей его сервиса).
func (s *Session) Probe(ctx context.Context, hc *http.Client) (int, error) {
	return probe(ctx, hc, s.URL, s.Strict404)
}

func probe(ctx context.Context, hc *http.Client, url string, strict404 bool) (int, error) {
	if hc == nil {
		hc = Client()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "rtk-tunnel-probe")
	req.Header.Set("Bypass-Tunnel-Reminder", "1") // localtunnel: без страницы-напоминания
	resp, err := hc.Do(req)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return 0, fmt.Errorf("%w: %v", ErrNoName, err)
		}
		return 0, fmt.Errorf("%w: %v", ErrDead, err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()
	if resp.StatusCode == 530 || (strict404 && resp.StatusCode == http.StatusNotFound) {
		return resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrDead, resp.StatusCode)
	}
	// 502–504: сервис туннеля не достучался до клиента (localhost.run/serveo отдают 502, когда SSH-соединения
	// уже нет). Наш прокси сам отвечает 502 только если не отвечает приложение за ним — это не смерть туннеля.
	if resp.StatusCode >= 502 && resp.StatusCode <= 504 && !strings.Contains(string(body), "Приложение за туннелем") {
		return resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrDead, resp.StatusCode)
	}
	return resp.StatusCode, nil
}
