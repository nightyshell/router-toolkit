// rtk — router toolkit: одна утилита из модулей для Entware на Keenetic и клонах.
// Использование: rtk <модуль> <команда> [аргументы] | rtk daemon | rtk modules
package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/rlog"
	"github.com/nightyshell/router-toolkit/internal/tz"
)

var version = "dev" // -ldflags "-X main.version=..."

func main() {
	// Экономия RAM на роутере: мягкий лимит кучи и более частый GC.
	// Переопределяется переменными GOMEMLIMIT/GOGC.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(24 << 20)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	cfgPath := flag.String("c", config.DefaultPath, "файл конфигурации")
	flag.Usage = usage
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	// Клиент для подключающегося (ProxyCommand): работает на любой Linux-машине, без конфига и журнала роутера.
	if len(args) >= 2 && args[0] == "debug" && args[1] == "connect" {
		os.Exit(debugConnect(args[2:]))
	}
	if args[0] == "watchdog" {
		runWatchdog()
		return
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("конфиг: %v", err)
	}
	applyTZ(cfg)
	env := &core.Env{Cfg: cfg, Out: os.Stdout, UI: core.NewCLIUI()}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "version":
		fmt.Println("rtk", version)
		return
	case "modules":
		for _, m := range core.Modules() {
			fmt.Printf("%s:\n", m.Name())
			for _, c := range m.Commands() {
				tg := ""
				if c.TG {
					tg = " [tg]"
				}
				fmt.Printf("  %-14s %s%s\n", c.Name, c.Help, tg)
			}
		}
		return
	case "self-update":
		os.Exit(runSelfUpdate(ctx, env, args[1:]))
	case "daemon":
		signal.Ignore(syscall.SIGHUP) // закрытие SSH-сессии, из которой запущен init-скрипт, не должно убивать демона
		runDaemon(ctx, env)
		return
	case "setup":
		if err := runSetup(ctx, env, args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "ошибка:", err)
			os.Exit(1)
		}
		return
	}
	if len(args) < 2 {
		usage()
		os.Exit(2)
	}
	c, err := core.Find(args[0], args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := core.Exec(ctx, env, c, args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(1)
	}
}

func runDaemon(ctx context.Context, env *core.Env) {
	if err := rlog.Setup(rlog.DefaultPath); err != nil {
		log.Printf("журнал %s недоступен: %v", rlog.DefaultPath, err)
	}
	log.SetFlags(log.LstdFlags)
	log.Printf("rtk %s: старт демона (pid %d)", version, os.Getpid())
	startSupervision(ctx, env)
	errc := make(chan error, 8)
	var wg sync.WaitGroup
	for _, m := range core.Modules() {
		m := m
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Паника модуля не должна ронять демон: пишем в журнал и запускаем модуль заново (пауза растёт до 5 мин).
			backoff := 5 * time.Second
			for ctx.Err() == nil {
				began := time.Now()
				var err error
				if perr := safe.Run("модуль "+m.Name(), func() { err = m.Start(ctx, env) }); perr != nil {
					log.Printf("модуль %s: перезапуск через %v", m.Name(), backoff)
					sleepCtx(ctx, backoff)
					if time.Since(began) > time.Hour {
						backoff = 5 * time.Second
					} else {
						backoff = min(backoff*2, 5*time.Minute)
					}
					continue
				}
				if err != nil && ctx.Err() == nil {
					log.Printf("модуль %s: %v", m.Name(), err)
				}
				return
			}
		}()
	}
	select {
	case <-ctx.Done():
	case err := <-errc:
		log.Print(err)
	}
	log.Print("остановка")
	// Дать модулям прибраться (туннели — дочерние процессы, без этого они остаются сиротами), но не зависнуть.
	done := make(chan struct{})
	go func() { defer safe.Recover("rtk/main"); wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Print("модули не завершились за 10 с")
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `rtk %s — router toolkit для Entware
  rtk modules                 список модулей и команд
  rtk <модуль> <команда> ...  выполнить команду
  rtk setup                   первичная настройка Telegram-бота (--status, --reset)
  rtk daemon                  фоновый режим (Telegram-бот, таймеры)
  rtk self-update             обновить rtk из релиза GitHub (--version vX, --check, --no-restart, --force)
  rtk version
флаги: -c %s
`, version, config.DefaultPath)
}

// applyTZ ставит часовой пояс роутера как местный: время в сообщениях бота («доступ до …», тихие часы)
// должно совпадать с часами пользователя, а не с UTC демона. См. internal/tz.
func applyTZ(cfg *config.Config) {
	var clock []byte
	if raw, err := keenetic.New().Raw("show/clock/date"); err == nil {
		clock = raw
	}
	loc, _ := tz.Pick(clock, cfg.Str("tz.offset", ""), time.Local)
	time.Local = loc
}
