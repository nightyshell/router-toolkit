package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInitDEnable(t *testing.T) {
	dir := t.TempDir()
	sc := filepath.Join(dir, "S99rtk")
	s := InitD{Script: sc}
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(sc)
	if string(b) != InitScript {
		t.Fatal("скрипт создан не из шаблона")
	}
	st, _ := os.Stat(sc)
	if st.Mode().Perm()&0o111 == 0 {
		t.Fatal("скрипт не исполняемый")
	}
	// ENABLED=no → yes, остальное нетронуто
	os.WriteFile(sc, []byte(strings.Replace(InitScript, "ENABLED=yes", "ENABLED=no", 1)+"# моё\n"), 0o755)
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(sc)
	if !strings.Contains(string(b), "ENABLED=yes") || !strings.Contains(string(b), "# моё") {
		t.Fatalf("%s", b)
	}
	if err := (InitD{Script: filepath.Join(dir, "no", "S99rtk")}).Enable(); err == nil {
		t.Fatal("без каталога init.d должна быть ошибка")
	}
}

func TestInitDPidsFakeProc(t *testing.T) {
	proc := t.TempDir()
	mk := func(pid, cmdline string) {
		os.MkdirAll(filepath.Join(proc, pid), 0o755)
		os.WriteFile(filepath.Join(proc, pid, "cmdline"), []byte(cmdline), 0o644)
	}
	mk("101", "/opt/bin/rtk\x00daemon\x00")
	mk("102", "/opt/bin/rtk\x00-c\x00/x.conf\x00daemon\x00")
	mk("103", "/opt/bin/rtk\x00setup\x00")    // сам setup — не демон
	mk("104", "/usr/bin/other\x00daemon\x00") // чужой daemon
	mk("105", "/opt/bin/rtk\x00router\x00wan\x00--debug\x00")
	got := InitD{Proc: proc}.pids()
	if len(got) != 2 {
		t.Fatalf("pids=%v", got)
	}
}

func TestInitDStopKillsOnlyDaemon(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("нет bash")
	}
	// argv[0] = <dir>/rtk, последний аргумент = daemon → выглядит как демон rtk
	d := exec.Command(bash, "-c", `exec -a /tmp/rtk bash -c 'sleep 30; :' daemon`)
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	go d.Wait()
	// «rtk setup»: не должен быть убит
	o := exec.Command(bash, "-c", `exec -a /tmp/rtk bash -c 'sleep 30; :' setup`)
	if err := o.Start(); err != nil {
		t.Fatal(err)
	}
	defer o.Process.Kill()
	go o.Wait()
	s := InitD{}
	for i := 0; i < 40 && !s.Running(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !s.Running() {
		t.Fatal("демон-имитация не найден")
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Running() {
		t.Fatal("демон не остановлен")
	}
	if err := o.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("посторонний «rtk setup» убит: %v", err)
	}
}
