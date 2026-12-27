package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/netx"
	"github.com/nightyshell/router-toolkit/internal/selfupdate"
	"github.com/nightyshell/router-toolkit/internal/tgcheck"
)

// Самообновление rtk: бот («🧩 Entware и rtk» → «🔄 Обновить rtk») и `rtk self-update`.
// Установка: скачать выпуск, сверить SHA256SUMS, проверить место и запуск нового бинарника, подменить
// /opt/bin/rtk (прежний остаётся как rtk.bak), перезапустить демон отдельным процессом (проверка и откат).

var updMu sync.Mutex // одно обновление за раз

func updRepo(env *core.Env) string { return env.Cfg.Str("update.repo", selfupdate.DefaultRepo) }
func updBin(env *core.Env) string  { return env.Cfg.Str("update.bin", "/opt/bin/rtk") }

func updDir() string {
	if st, err := os.Stat("/opt/tmp"); err == nil && st.IsDir() {
		return "/opt/tmp"
	}
	return os.TempDir()
}

// updNet выполняет fn через прямое соединение, а при ошибке — через первый рабочий маршрут из цепочки бота
// (GitHub бывает недоступен напрямую).
func updNet(ctx context.Context, env *core.Env, fallback bool, timeout time.Duration, fn func(hc *http.Client) error) error {
	hc, err := netx.HTTPClient(netx.Route("direct"), timeout)
	if err != nil {
		return err
	}
	first := fn(hc)
	if first == nil || ctx.Err() != nil || !fallback {
		return first
	}
	r, _ := tgcheck.Select(ctx, tgRoutes(ctx, env))
	if r == "" || r == "direct" {
		return first
	}
	hc2, err := netx.HTTPClient(r, timeout)
	if err != nil {
		return first
	}
	if err := fn(hc2); err != nil {
		return fmt.Errorf("%v; через %s: %w", first, r, err)
	}
	return nil
}

// UpdateInfo — результат проверки новой версии.
type UpdateInfo struct {
	Current, Latest string
	Notes           string
	Newer           bool
	Channel         string
	Fallback        bool
}

func updCheck(ctx context.Context, env *core.Env, fallback bool) (UpdateInfo, error) {
	var rel selfupdate.Release
	ch := updChannel(env)
	err := updNet(ctx, env, fallback, 30*time.Second, func(hc *http.Client) error {
		r, err := updLatest(ctx, hc, env, ch)
		rel = r
		return err
	})
	if err != nil {
		return UpdateInfo{Current: version, Channel: ch}, err
	}
	return UpdateInfo{Current: version, Latest: rel.Tag, Notes: rel.Notes, Newer: selfupdate.Newer(version, rel.Tag), Channel: ch, Fallback: rel.Fallback}, nil
}

// updApply — заменить бинарник выпуском tag и (если restart) перезапустить демон.
func updApply(ctx context.Context, env *core.Env, tag string, restart bool, out io.Writer) error {
	if !updMu.TryLock() {
		return errors.New("обновление уже идёт")
	}
	defer updMu.Unlock()
	if !updActive.Load() { // из командной строки (из бота блокировка ставится раньше, с адресом сообщения)
		if !beginUpdate(version, tag, 0, 0) {
			return errors.New("обновление уже идёт")
		}
	}
	say := func(s string) { fmt.Fprintln(out, s) }
	err := updNet(ctx, env, true, 10*time.Minute, func(hc *http.Client) error {
		return selfupdate.Replace(ctx, hc, selfupdate.Options{Repo: updRepo(env), Tag: tag, Bin: updBin(env), Log: say})
	})
	if err != nil {
		endUpdateFailed()
		return err
	}
	savePendingNotes(ctx, env, tag) // описание релиза для уведомления после перезапуска
	if !restart {
		endUpdateFailed() // перезапуска не будет — блокировка не нужна
		say("перезапуск не запрошен: новая версия заработает после перезапуска демона (/opt/etc/init.d/S99rtk restart)")
		return nil
	}
	dir := updDir()
	if err := selfupdate.Restart(selfupdate.RestartOptions{Bin: updBin(env), Ready: readyFile(env), Dir: dir, NewTag: tag}); err != nil {
		endUpdateFailed()
		return fmt.Errorf("версия %s установлена, но перезапуск не запущен: %w", tag, err)
	}
	say("демон перезапустится через несколько секунд (в фоне); если новая версия не запустится — вернётся прежняя")
	say("журнал перезапуска: " + selfupdate.LogFile(dir))
	return nil
}

// runSelfUpdate — `rtk self-update [--version vX] [--check] [--no-restart] [--force]`.
func runSelfUpdate(ctx context.Context, env *core.Env, args []string) int {
	if len(args) > 0 && args[0] == "channel" {
		return runUpdateChannel(env, args[1:])
	}
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	ver := fs.String("version", "", "поставить эту версию (тег релиза), а не новейшую")
	check := fs.Bool("check", false, "только проверить, есть ли новая версия")
	noRestart := fs.Bool("no-restart", false, "не перезапускать демон")
	force := fs.Bool("force", false, "переустановить, даже если версия та же")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	tag := *ver
	if tag == "" {
		info, err := updCheck(context.Background(), env, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ошибка: не удалось проверить версию:", err)
			return 1
		}
		fmt.Println("канал обновлений:", selfupdate.DescribeChannel(info.Channel))
		if info.Fallback {
			fmt.Println("стабильных версий пока нет — используется новейшая тестовая сборка")
		}
		fmt.Printf("сейчас %s, новейшая %s\n", info.Current, info.Latest)
		if *check {
			if info.Newer {
				fmt.Println("есть новая версия: rtk self-update")
			}
			return 0
		}
		if !info.Newer && !*force {
			fmt.Println("уже стоит новейшая версия (--force — переустановить)")
			return 0
		}
		tag = info.Latest
	} else {
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		if strings.TrimPrefix(tag, "v") == strings.TrimPrefix(version, "v") && !*force {
			fmt.Println("эта версия уже стоит (--force — переустановить)")
			return 0
		}
	}
	if err := updApply(ctx, env, tag, !*noRestart, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		return 1
	}
	return 0
}

// ---- проверка новой версии для уведомления ----

var (
	relMu    sync.Mutex
	relAt    time.Time
	relCache UpdateInfo
	relOK    bool
	relCh    string
)

// updReleaseProbe — для монитора: не чаще раза в 6 часов (при ошибке — раз в 30 минут).
func updReleaseProbe(env *core.Env) func(ctx context.Context) (tag, notes string, ok bool) {
	return func(ctx context.Context) (string, string, bool) {
		relMu.Lock()
		defer relMu.Unlock()
		wait := 6 * time.Hour
		if !relOK {
			wait = 30 * time.Minute
		}
		ch := updChannel(env)
		if relCh != ch { // канал сменили в боте или из CLI — проверить заново
			relAt = time.Time{}
			relCache = UpdateInfo{}
			relOK = false
			relCh = ch
		}
		if !relAt.IsZero() && time.Since(relAt) < wait {
			return relCache.Latest, relCache.Notes, relOK
		}
		relAt = time.Now()
		cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		info, err := updCheck(cctx, env, false) // без запасных маршрутов: не гоняем пробы Telegram ради уведомления
		relCh = info.Channel
		relOK = err == nil
		if err == nil {
			relCache = info
		}
		return relCache.Latest, relCache.Notes, relOK
	}
}
