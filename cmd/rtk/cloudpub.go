//go:build !no_remote

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/nightyshell/router-toolkit/internal/safe"
	"log"
	"os"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/cloudpub"
	"github.com/nightyshell/router-toolkit/internal/core"
)

// CloudPub: токен хранится в rtk.conf (cloudpub.token, файл 0600) и в конфиге клиента clo
// (/opt/etc/rtk/cloudpub/clo.toml). В журнал и сообщения попадают только последние 4 символа.

const cloudpubKey = "cloudpub.token"

// bindCloudPub — откуда клиент берёт токен (rtk.conf этого процесса).
func bindCloudPub(env *core.Env) {
	cloudpub.TokenFunc = func() string { return env.Cfg.Str(cloudpubKey, "") }
}

func cloudpubOn(env *core.Env) bool { return env.Cfg.Has(cloudpubKey) }

// cloudpubState — для бота: подключён ли и что показать.
func cloudpubState(env *core.Env) (bool, string) {
	tok := env.Cfg.Str(cloudpubKey, "")
	if tok == "" {
		return false, ""
	}
	s := "токен " + cloudpub.Mask(tok)
	if !cloudpub.Installed() {
		s += ", клиент скачается при первом открытии доступа"
	}
	return true, s
}

// cloudpubConnect — проверить и сохранить присланный токен (или email и пароль).
func cloudpubConnect(ctx context.Context, env *core.Env, secret string) (string, error) {
	c, err := cloudpub.ParseSecret(secret)
	if err != nil {
		return "", err
	}
	bindCloudPub(env)
	how := "токен"
	if c.Email != "" {
		how = "вход по email"
	}
	tok, err := cloudpub.Connect(ctx, c)
	if err != nil {
		log.Printf("cloudpub: подключение (%s) не удалось: %v", how, err)
		return "", err
	}
	if err := env.Cfg.Update(map[string]string{cloudpubKey: tok}); err != nil {
		return "", fmt.Errorf("токен проверен, но не сохранился в rtk.conf: %w", err)
	}
	log.Printf("cloudpub: подключён (%s, токен %s)", how, cloudpub.Mask(tok))
	return "токен " + cloudpub.Mask(tok), nil
}

// cloudpubDisconnect — забыть токен (открытые доступы через CloudPub закрываются при следующем перезапуске туннеля).
func cloudpubDisconnect(env *core.Env) error {
	if err := env.Cfg.Update(map[string]string{cloudpubKey: ""}); err != nil {
		return err
	}
	stopProvider(cloudpub.ID)
	log.Printf("cloudpub: отключён")
	return cloudpub.Disconnect()
}

// stopProvider останавливает туннели одного провайдера во всех открытых доступах.
func stopProvider(id string) {
	tunMu.Lock()
	defer tunMu.Unlock()
	for _, a := range accesses {
		for _, l := range a.Links {
			if l.P.ID == id && l.S != nil {
				safe.Go("cloudpub", func() { l.S.Stop() })
			}
		}
	}
}

// cmdCloudPub: rtk remote cloudpub [status|connect|disconnect]. connect читает токен (или «email пароль»)
// со стандартного ввода, чтобы секрет не попал в список процессов и историю оболочки.
func cmdCloudPub(ctx context.Context, env *core.Env, a []string) error {
	op := "status"
	if len(a) > 0 {
		op = a[0]
	}
	switch op {
	case "status":
		on, info := cloudpubState(env)
		if !on {
			fmt.Fprintln(env.Out, "CloudPub не подключён. Регистрация:", cloudpub.SignUpURL, "— токен на главной странице", cloudpub.DashboardURL)
			fmt.Fprintln(env.Out, "Подключить: echo <токен> | rtk remote cloudpub connect   (или «email пароль»)")
		} else {
			fmt.Fprintln(env.Out, "CloudPub подключён:", info)
		}
		fmt.Fprintf(env.Out, "клиент: %s (%s), установлен: %v\n", cloudpub.BinPath, cloudpub.Arch(), cloudpub.Installed())
		return nil
	case "connect":
		fmt.Fprintln(os.Stderr, "Вставьте токен CloudPub (или «email пароль») и нажмите Enter:")
		ln, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && strings.TrimSpace(ln) == "" {
			return errors.New("ничего не прочитано со стандартного ввода")
		}
		info, err := cloudpubConnect(ctx, env, ln)
		if err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "✅ CloudPub подключён:", info)
		return nil
	case "disconnect":
		if err := cloudpubDisconnect(env); err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "CloudPub отключён")
		return nil
	}
	return errors.New("использование: cloudpub [status|connect|disconnect]")
}
