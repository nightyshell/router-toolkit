package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Service — управление фоновым демоном rtk.
type Service interface {
	Running() bool
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
	Enable() error
}

// InitScript — содержимое /opt/etc/init.d/S99rtk (то же, что packaging/init.d/S99rtk).
const InitScript = `#!/bin/sh
# Entware init-скрипт (rc.func из пакета opt-ndmsv2/entware).
ENABLED=yes
PROCS=rtk
ARGS="daemon"
PREARGS=""
DESC="router toolkit"
PATH=/opt/sbin:/opt/bin:/opt/usr/sbin:/opt/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin
export GOMEMLIMIT=${GOMEMLIMIT:-24MiB}

. /opt/etc/init.d/rc.func
`

// InitD — реализация через Entware init-скрипт и сканирование /proc.
type InitD struct {
	Script string   // по умолчанию /opt/etc/init.d/S99rtk (только для автозапуска при загрузке)
	Proc   string   // по умолчанию /proc
	Exe    string   // бинарник rtk (по умолчанию — текущий)
	Args   []string // аргументы перед daemon, например -c путь
}

func (s InitD) script() string {
	if s.Script != "" {
		return s.Script
	}
	return "/opt/etc/init.d/S99rtk"
}

func (s InitD) proc() string {
	if s.Proc != "" {
		return s.Proc
	}
	return "/proc"
}

// pids: процессы «<что-то>/rtk daemon», кроме текущего.
func (s InitD) pids() []int {
	ents, _ := os.ReadDir(s.proc())
	var out []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.proc(), e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		a := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		if len(a) >= 2 && filepath.Base(a[0]) == "rtk" && a[len(a)-1] == "daemon" {
			out = append(out, pid)
		}
	}
	return out
}

func (s InitD) Running() bool { return len(s.pids()) > 0 }

// Stop и Start сознательно не используют `S99rtk stop|start`: rc.func из Entware делает
// `killall rtk` и проверяет `pidof rtk`, то есть задел бы и сам запущенный `rtk setup`
// (а `start` решил бы, что демон уже работает). Поэтому процессы ищем по /proc
// (только «<…>/rtk … daemon»), а запускаем сами. Автозапуск при загрузке остаётся за S99rtk.
func (s InitD) Stop(ctx context.Context) error {
	for _, p := range s.pids() {
		syscall.Kill(p, syscall.SIGTERM)
	}
	for i := 0; i < 40 && s.Running(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	for _, p := range s.pids() {
		syscall.Kill(p, syscall.SIGKILL)
	}
	for i := 0; i < 20 && s.Running(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	if s.Running() {
		return errors.New("демон rtk не остановился")
	}
	return nil
}

// Start запускает `rtk [-c конфиг] daemon` в отдельной сессии (переживает закрытие SSH).
func (s InitD) Start(ctx context.Context) error {
	if s.Running() {
		return nil
	}
	exe := s.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	args := append(append([]string{}, s.Args...), "daemon")
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "GOMEMLIMIT=24MiB")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запуск %s: %w", exe, err)
	}
	go cmd.Wait() // не оставлять зомби, пока жив setup
	for i := 0; i < 20 && !s.Running(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	if !s.Running() {
		return errors.New("после запуска процесс rtk daemon не найден")
	}
	return nil
}

var enabledRe = regexp.MustCompile(`(?m)^ENABLED=.*$`)

// Enable создаёт скрипт, если его нет, и ставит ENABLED=yes.
func (s InitD) Enable() error {
	b, err := os.ReadFile(s.script())
	if os.IsNotExist(err) {
		if _, e := os.Stat(filepath.Dir(s.script())); e != nil {
			return fmt.Errorf("нет каталога %s (Entware не установлен?)", filepath.Dir(s.script()))
		}
		return os.WriteFile(s.script(), []byte(InitScript), 0o755)
	}
	if err != nil {
		return err
	}
	if !enabledRe.Match(b) {
		return fmt.Errorf("в %s нет строки ENABLED=; включите вручную", s.script())
	}
	nb := enabledRe.ReplaceAll(b, []byte("ENABLED=yes"))
	if string(nb) != string(b) {
		return os.WriteFile(s.script(), nb, 0o755)
	}
	return nil
}
