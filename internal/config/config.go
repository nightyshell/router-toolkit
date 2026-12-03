// Package config: плоский key=value конфиг без внешних зависимостей
// (/opt/etc/rtk/rtk.conf). Ключи вида section.key.
package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

const DefaultPath = "/opt/etc/rtk/rtk.conf"

type Config struct {
	Path string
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
	if v, ok := c.kv[k]; ok && v != "" {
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

func (c *Config) Set(k, v string) { c.kv[k] = v }
