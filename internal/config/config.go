// Package config: плоский key=value конфиг без внешних зависимостей
// (/opt/etc/rtk/rtk.conf). Ключи вида section.key.
package config

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultPath = "/opt/etc/rtk/rtk.conf"

type Config struct {
	Path string
	mu   sync.RWMutex // конфиг читают демон, бот и монитор одновременно
	kv   map[string]string
}

func Load(path string) (*Config, error) {
	c := &Config{Path: path, kv: map[string]string{}}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		c.kv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return c, sc.Err()
}

func (c *Config) Str(k, def string) string {
	c.mu.RLock()
	v, ok := c.kv[k]
	c.mu.RUnlock()
	if ok && v != "" {
		return v
	}
	return def
}

func (c *Config) List(k string, def []string) []string {
	v := c.Str(k, "")
	if v == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (c *Config) Bool(k string, def bool) bool {
	if b, err := strconv.ParseBool(c.Str(k, "")); err == nil {
		return b
	}
	return def
}

func (c *Config) Dur(k string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(c.Str(k, "")); err == nil {
		return d
	}
	return def
}

func (c *Config) Set(k, v string) { c.mu.Lock(); c.kv[k] = v; c.mu.Unlock() }

// Has: ключ задан и непустой.
func (c *Config) Has(k string) bool { return c.Str(k, "") != "" }

// Update записывает значения в файл конфигурации, сохраняя остальные строки и комментарии:
// существующая строка `key = ...` заменяется, новые ключи дописываются в конец.
// Запись атомарная (временный файл + rename), права 0600 (в конфиге токен бота).
// Значения не должны содержать перевод строки.
func (c *Config) Update(kv map[string]string) error {
	for k, v := range kv {
		if strings.ContainsAny(k+v, "\r\n") {
			return os.ErrInvalid
		}
	}
	var lines []string
	if b, err := os.ReadFile(c.Path); err == nil {
		lines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	} else if !os.IsNotExist(err) {
		return err
	}
	done := map[string]bool{}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		k, _, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if v, ok := kv[k]; ok {
			lines[i] = k + " = " + v
			done[k] = true
		}
	}
	var keys []string
	for k := range kv {
		if !done[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		if len(lines) == 0 {
			lines = append(lines, "# /opt/etc/rtk/rtk.conf — плоский key = value")
		}
		lines = append(lines, "", "# --- добавлено rtk setup ---")
		for _, k := range keys {
			lines = append(lines, k+" = "+kv[k])
		}
	}
	data := []byte(strings.Join(lines, "\n") + "\n")
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.Path), ".rtk.conf.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), c.Path); err != nil {
		return err
	}
	c.mu.Lock()
	for k, v := range kv {
		c.kv[k] = v
	}
	c.mu.Unlock()
	return nil
}
