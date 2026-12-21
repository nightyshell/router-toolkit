// Package cloudpub — туннели CloudPub (cloudpub.ru): серверы в России (Selectel, Москва), поэтому ссылки
// открываются у пользователей в РФ без VPN, в отличие от зарубежных бесплатных туннелей.
//
// Работаем только через официальный клиент clo (открытый код: github.com/ermak-dev/cloudpub):
//   - клиент скачивается при первом подключении (статический бинарник ~5 МБ для aarch64, ~6,5 МБ для mipsel);
//   - авторизация — токен из личного кабинета (clo set token) или вход по email и паролю (clo login,
//     пароль передаём через переменную окружения CLO_PASSWORD, не в аргументах);
//   - публикация: clo publish -n rtk http 127.0.0.1:<порт> → «Сервис опубликован: … -> https://<имя>.cloudpub.ru:443/».
//
// Регистрацию аккаунта не автоматизируем (там подтверждение телефона): пользователь регистрируется сам.
// Токен хранится в rtk.conf (cloudpub.token, 0600) и в конфиге клиента /opt/etc/rtk/cloudpub/clo.toml
// (каталог 0700, файл 0600); в журнал не пишется никогда.
package cloudpub

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ID провайдера в списке туннелей.
const ID = "cloudpub"

// Ссылки для пользователя.
const (
	SignUpURL    = "https://cloudpub.ru/auth/sign-up"
	DashboardURL = "https://cloudpub.ru/dashboard" // токен — на главной странице личного кабинета
)

// Version — проверенная версия клиента (контрольные суммы ниже).
const Version = "3.7.1210"

// sums — sha256 архивов clo-<Version>-stable-linux-<arch>.tar.gz с cloudpub.ru/download/stable.
var sums = map[string]string{
	"aarch64": "6e6209f9e41bbe84680a8c5faa085cc7e8f3a2d54e4b0b99bb6dbceb02c5c7b9",
	"mipsel":  "d939a060e5a3dcfa5d8e12373407e292ba28a723aac27c4a4b452c507b8e8b79",
	"x86_64":  "14382536d7c88a94a1cf245f88d12f80d611d595670bf4a87ed90a4e8d9e3c14",
}

// Пути (переменные — для тестов).
var (
	BinPath  = "/opt/share/rtk/clo"
	ConfDir  = "/opt/etc/rtk/cloudpub"
	CacheDir = "/tmp/rtk-cloudpub" // журнал клиента (до 2×10 МБ) — в ОЗУ, не на /opt
	BaseURL  = "https://cloudpub.ru"
	httpc    = &http.Client{Timeout: 3 * time.Minute}
	timeout  = 45 * time.Second // проверка токена, вход, список публикаций
)

// TokenFunc — откуда взять сохранённый токен (rtk.conf: cloudpub.token); задаёт main.
var TokenFunc func() string

// Ошибки, понятные пользователю.
var (
	ErrBadToken = errors.New("CloudPub не принял токен — проверьте, что скопировали его целиком")
	ErrBadLogin = errors.New("CloudPub: неверный email или пароль")
	ErrNoToken  = errors.New("CloudPub не подключён: «🔓 Удалённый доступ» → «⚙️ Настройка доступа» → «🇷🇺 CloudPub»")
)

var mu sync.Mutex // установка клиента и правка его конфига

// ConfPath — конфиг клиента с токеном.
func ConfPath() string { return filepath.Join(ConfDir, "clo.toml") }

// Arch — имя архитектуры в названии архива CloudPub.
func Arch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "aarch64"
	case "mipsle":
		return "mipsel"
	case "amd64":
		return "x86_64"
	case "arm":
		return "arm"
	case "386":
		return "i686"
	}
	return runtime.GOARCH
}

// ArchiveURL — адрес архива клиента для этой архитектуры.
func ArchiveURL(version string) string {
	return fmt.Sprintf("%s/download/stable/clo-%s-stable-linux-%s.tar.gz", BaseURL, version, Arch())
}

// Installed — клиент уже скачан.
func Installed() bool {
	st, err := os.Stat(BinPath)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

// Env — окружение клиента: журнал и кеш в /tmp, а не в $HOME на /opt.
func Env(extra ...string) []string { return EnvIn(CacheDir, extra...) }

// EnvIn — то же с другим каталогом кеша (второй клиент не должен делить кеш и журнал с первым).
func EnvIn(cache string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CACHE_HOME=") || strings.HasPrefix(kv, "CLO_PASSWORD=") ||
			strings.HasPrefix(kv, "PASSWORD=") {
			continue
		}
		env = append(env, kv)
	}
	return append(append(env, "HOME="+cache, "XDG_CACHE_HOME="+cache), extra...)
}

// Второй, независимый клиент для «🛠 Доступа для отладки». У CloudPub одно соединение на agent_id: два clo с одним
// конфигом выбивают друг друга (раз в минуту одна из публикаций отвечает 503). Поэтому у отладки свой конфиг
// (тот же токен, свой agent_id), свой кеш и своё имя публикации.
const (
	DebugName     = "rtk-debug"
	DebugCacheDir = "/tmp/rtk-cloudpub-debug"
)

// DebugConfPath — конфиг клиента отладки.
func DebugConfPath() string { return filepath.Join(ConfDir, "clo-debug.toml") }

// DebugPublishArgs — публикация порта клиентом отладки.
func DebugPublishArgs(port int) []string {
	return []string{"-l", "warn", "-c", DebugConfPath(), "publish", "-n", DebugName, "http", "127.0.0.1:" + strconv.Itoa(port)}
}

// DebugEnv — окружение клиента отладки.
func DebugEnv() []string { return EnvIn(DebugCacheDir) }

// PrepareDebug — как Prepare, но для клиента отладки.
func PrepareDebug(ctx context.Context) error {
	return prepare(ctx, DebugConfPath(), DebugEnv(), DebugName)
}

// PublishArgs — аргументы clo для публикации локального порта (имя «rtk» видно в личном кабинете).
func PublishArgs(port int) []string {
	return []string{"-l", "warn", "-c", ConfPath(), "publish", "-n", "rtk", "http", "127.0.0.1:" + strconv.Itoa(port)}
}

// ---------- установка клиента ----------

// Install скачивает клиент, если его нет. Свободное место проверяется до записи; архив держим в памяти
// (~3 МБ), на диск пишется только сам clo.
func Install(ctx context.Context) error {
	mu.Lock()
	defer mu.Unlock()
	if Installed() {
		return nil
	}
	if _, ok := sums[Arch()]; !ok {
		return fmt.Errorf("CloudPub: нет клиента для архитектуры %s", Arch())
	}
	data, err := download(ctx, ArchiveURL(Version))
	if err != nil {
		return err
	}
	if got := sha256hex(data); got != sums[Arch()] {
		return fmt.Errorf("CloudPub: контрольная сумма архива не совпала (%s…) — скачивание прервано", got[:12])
	}
	return installFrom(data)
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "rtk")
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CloudPub: не удалось скачать клиент: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CloudPub: клиент не скачался (HTTP %d, %s)", resp.StatusCode, url)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// freeBytes — свободное место в файловой системе каталога (переменная — для тестов).
var freeBytes = func(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

const spare = 1 << 20 // оставляем на /opt хотя бы 1 МБ сверх клиента

func installFrom(archive []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("CloudPub: архив повреждён: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return errors.New("CloudPub: в архиве нет файла clo")
		}
		if err != nil {
			return fmt.Errorf("CloudPub: архив повреждён: %w", err)
		}
		if filepath.Base(h.Name) != "clo" || h.Typeflag != tar.TypeReg {
			continue
		}
		dir := filepath.Dir(BinPath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if free, err := freeBytes(dir); err == nil && free < uint64(h.Size)+spare {
			return fmt.Errorf("CloudPub: для клиента нужно %.1f МБ на %s, свободно %.1f МБ", mb(uint64(h.Size)+spare), dir, mb(free))
		}
		tmp := BinPath + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(f, io.LimitReader(tr, h.Size))
		if err := f.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			os.Remove(tmp)
			return fmt.Errorf("CloudPub: не удалось записать клиент: %w", cerr)
		}
		return os.Rename(tmp, BinPath)
	}
}

func mb(b uint64) float64 { return float64(b) / (1 << 20) }

// ---------- конфиг клиента ----------

var tokenLine = regexp.MustCompile(`(?m)^token\s*=.*\n?`)

// setTokenTOML вписывает токен верхним ключом (до первой [секции]: иначе TOML отнесёт его к секции).
func setTokenTOML(b []byte, tok string) []byte {
	b = tokenLine.ReplaceAll(b, nil)
	line := []byte("token = " + strconv.Quote(tok) + "\n")
	return append(line, b...)
}

// tokenFromTOML — токен из конфига клиента ("" — нет).
func tokenFromTOML(b []byte) string {
	m := regexp.MustCompile(`(?m)^token\s*=\s*"([^"]*)"`).FindSubmatch(b)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// run запускает clo с конфигом conf и возвращает его вывод (без управляющих символов).
func run(ctx context.Context, conf string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, BinPath, append([]string{"-l", "warn", "-c", conf}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(cleanOut(string(out)))
	os.Chmod(conf, 0o600) // клиент пишет конфиг с 0644
	if err != nil {
		switch {
		case strings.Contains(s, "Неверный ключ API") || strings.Contains(s, "Invalid API key"):
			return s, ErrBadToken
		case strings.Contains(s, "Неверный email или пароль") || strings.Contains(s, "Invalid email or password"):
			return s, ErrBadLogin
		case ctx.Err() != nil:
			return s, errors.New("CloudPub не ответил вовремя")
		}
		if s == "" {
			s = err.Error()
		}
		return s, fmt.Errorf("CloudPub: %s", lastLine(s))
	}
	return s, nil
}

var escRe = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

func cleanOut(s string) string { return escRe.ReplaceAllString(strings.ReplaceAll(s, "\r", "\n"), "") }

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(ls[len(ls)-1])
	if r := []rune(l); len(r) > 200 {
		l = string(r[:200]) + "…"
	}
	return l
}

// ensureConf создаёт конфиг клиента (clo сам заполняет agent_id/hwid) и вписывает токен. Вызывать под mu.
func ensureConf(ctx context.Context, conf string, env []string, tok string) error {
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		return err
	}
	os.Chmod(filepath.Dir(conf), 0o700)
	b, err := os.ReadFile(conf)
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		if _, err := run(ctx, conf, env, "options"); err != nil {
			return err
		}
		if b, err = os.ReadFile(conf); err != nil {
			return fmt.Errorf("CloudPub: клиент не создал конфиг: %w", err)
		}
	}
	if tokenFromTOML(b) == tok {
		return os.Chmod(conf, 0o600)
	}
	return writeFile(conf, setTokenTOML(b, tok))
}

func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------- подключение ----------

// Credentials — то, что прислал пользователь: токен или «email пароль».
type Credentials struct {
	Token, Email, Password string
}

// ParseSecret разбирает сообщение пользователя.
func ParseSecret(s string) (Credentials, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Credentials{}, errors.New("пустое сообщение")
	}
	f := strings.Fields(s)
	if strings.Contains(f[0], "@") && len(f) >= 2 {
		// пароль — всё после email (пароль может содержать пробелы внутри)
		pw := strings.TrimSpace(strings.TrimPrefix(s, f[0]))
		return Credentials{Email: f[0], Password: pw}, nil
	}
	if len(f) != 1 {
		return Credentials{}, errors.New("пришлите токен одной строкой без пробелов (или «email пароль» через пробел)")
	}
	if strings.Contains(s, "@") {
		return Credentials{}, errors.New("после email через пробел нужен пароль")
	}
	if len(s) < 8 || len(s) > 512 {
		return Credentials{}, errors.New("это не похоже на токен CloudPub — скопируйте его целиком из личного кабинета")
	}
	return Credentials{Token: s}, nil
}

// Connect ставит клиента (если нужно), получает и проверяет токен; возвращает проверенный токен.
// Сохранение в rtk.conf — на стороне вызывающего; конфиг клиента обновляется здесь.
func Connect(ctx context.Context, c Credentials) (string, error) {
	if err := Install(ctx); err != nil {
		return "", err
	}
	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(ConfDir, 0o700); err != nil {
		return "", err
	}
	tok := c.Token
	if c.Email != "" {
		tmp := filepath.Join(ConfDir, "login.toml")
		defer os.Remove(tmp)
		os.Remove(tmp)
		if _, err := run(ctx, tmp, Env("CLO_PASSWORD="+c.Password), "login", c.Email); err != nil {
			return "", err
		}
		b, _ := os.ReadFile(tmp)
		if tok = tokenFromTOML(b); tok == "" {
			return "", errors.New("CloudPub: вход выполнен, но клиент не сохранил токен")
		}
	}
	// проверка на отдельном конфиге: неверный токен не должен затереть рабочий
	chk := filepath.Join(ConfDir, "check.toml")
	defer os.Remove(chk)
	os.Remove(chk)
	if err := ensureConf(ctx, chk, Env(), tok); err != nil {
		return "", err
	}
	if _, err := run(ctx, chk, Env(), "ls"); err != nil {
		return "", err
	}
	if err := ensureConf(ctx, ConfPath(), Env(), tok); err != nil {
		return "", err
	}
	return tok, nil
}

// Disconnect удаляет токен из конфига клиента (сам клиент остаётся на диске для повторного подключения).
func Disconnect() error {
	mu.Lock()
	defer mu.Unlock()
	os.Remove(DebugConfPath())
	err := os.Remove(ConfPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Prepare — перед запуском туннеля: клиент на месте, токен в его конфиге, старые выключенные
// публикации «rtk» убраны (каждый запуск создаёт публикацию; чужие и работающие не трогаем).
func Prepare(ctx context.Context) error { return prepare(ctx, ConfPath(), Env(), "rtk") }

func prepare(ctx context.Context, conf string, env []string, name string) error {
	tok := ""
	if TokenFunc != nil {
		tok = TokenFunc()
	}
	if tok == "" {
		return ErrNoToken
	}
	if err := Install(ctx); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	if err := ensureConf(ctx, conf, env, tok); err != nil {
		return err
	}
	out, err := run(ctx, conf, env, "ls")
	if err != nil {
		if errors.Is(err, ErrBadToken) {
			return err
		}
		return nil // список не получили — не повод не запускать туннель
	}
	for _, guid := range stale(out, name) {
		run(ctx, conf, env, "unpublish", guid)
	}
	return nil
}

// staleRTK — guid выключенных публикаций с именем «rtk» из вывода clo ls
// («<статус> <guid> [rtk] http://127.0.0.1:<порт> -> https://<имя>.cloudpub.ru:443/»).
func staleRTK(ls string) []string { return stale(ls, "rtk") }

// stale — guid выключенных публикаций с данным именем.
func stale(ls, name string) []string {
	var r []string
	for _, ln := range strings.Split(ls, "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 || f[2] != "["+name+"]" || f[0] == "online" || f[0] == "starting" {
			continue
		}
		r = append(r, f[1])
	}
	return r
}

// Mask — токен для показа пользователю: только последние 4 символа.
func Mask(tok string) string {
	r := []rune(tok)
	if len(r) <= 4 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}
