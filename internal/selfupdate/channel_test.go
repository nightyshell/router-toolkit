package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/nightyshell/router-toolkit/internal/config"
)

type ghRel struct {
	Tag   string `json:"tag_name"`
	Draft bool   `json:"draft"`
	Pre   bool   `json:"prerelease"`
	Body  string `json:"body"`
}

func channelServer(t *testing.T, list []ghRel, apiFail bool, web string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases":
			if apiFail {
				http.Error(w, "limit", http.StatusForbidden)
				return
			}
			n, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if p < 1 {
				p = 1
			}
			start := (p - 1) * n
			if start > len(list) {
				start = len(list)
			}
			end := start + n
			if end > len(list) {
				end = len(list)
			}
			json.NewEncoder(w).Encode(list[start:end])
		case "/o/r/releases.atom":
			if web == "" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, web)
		default:
			http.NotFound(w, r)
		}
	}))
	oldAPI, oldSite := APIBase, SiteBase
	APIBase, SiteBase = srv.URL, srv.URL
	t.Cleanup(func() {
		srv.Close()
		APIBase, SiteBase = oldAPI, oldSite
	})
}

func TestLatestChannel(t *testing.T) {
	pre := func(v string) ghRel { return ghRel{Tag: v, Pre: true, Body: "notes " + v} }
	st := func(v string) ghRel { return ghRel{Tag: v, Body: "notes " + v} }
	draft := ghRel{Tag: "v9.0.0", Draft: true}

	var many []ghRel
	for i := 0; i < releasePageSize+3; i++ {
		many = append(many, pre(fmt.Sprintf("v0.3.%d-dev", i)))
	}
	many = append(many, st("v0.2.0"))

	for _, c := range []struct {
		name, ch string
		list     []ghRel
		want     string
		fallback bool
	}{
		{"main only prereleases", ChannelMain, []ghRel{pre("v0.1.23-dev"), pre("v0.1.24-dev")}, "v0.1.24-dev", true},
		{"dev only prereleases", ChannelDev, []ghRel{pre("v0.1.23-dev"), pre("v0.1.24-dev")}, "v0.1.24-dev", false},
		{"main ignores newer prerelease", ChannelMain, []ghRel{pre("v0.3.0-dev"), st("v0.2.0"), st("v0.1.9")}, "v0.2.0", false},
		{"dev takes newer prerelease", ChannelDev, []ghRel{st("v0.2.0"), pre("v0.3.0-dev")}, "v0.3.0-dev", false},
		{"dev takes newer stable", ChannelDev, []ghRel{pre("v0.2.0-dev"), st("v0.2.1")}, "v0.2.1", false},
		{"dev stable newer than same prerelease", ChannelDev, []ghRel{pre("v0.2.0-dev"), st("v0.2.0")}, "v0.2.0", false},
		{"main only stable", ChannelMain, []ghRel{st("v0.1.9"), st("v0.1.10")}, "v0.1.10", false},
		{"main ignores draft", ChannelMain, []ghRel{draft, pre("v0.1.24-dev")}, "v0.1.24-dev", true},
		{"main stable on next page", ChannelMain, many, "v0.2.0", false},
		{"dev across pages", ChannelDev, many, fmt.Sprintf("v0.3.%d-dev", releasePageSize+2), false},
		{"unknown channel is main", "", []ghRel{pre("v0.3.0-dev"), st("v0.2.0")}, "v0.2.0", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			channelServer(t, c.list, false, "")
			r, err := LatestChannel(context.Background(), http.DefaultClient, "o/r", c.ch)
			if err != nil {
				t.Fatal(err)
			}
			if r.Tag != c.want || r.Fallback != c.fallback {
				t.Fatalf("got %+v, want %s fallback=%v", r, c.want, c.fallback)
			}
			if r.Notes != "notes "+c.want {
				t.Fatalf("notes: %q", r.Notes)
			}
		})
	}
}

func TestLatestChannelWebFallback(t *testing.T) {
	atom := func(tags ...string) string {
		s := `<feed>`
		for _, tag := range tags {
			s += `<entry><link rel="alternate" href="https://github.com/o/r/releases/tag/` + tag + `"/></entry>`
		}
		return s + `</feed>`
	}
	for _, c := range []struct {
		name, ch, web, want string
		fallback            bool
	}{
		{"main", ChannelMain, atom("v0.3.0-dev", "v0.2.0"), "v0.2.0", false},
		{"dev", ChannelDev, atom("v0.3.0-dev", "v0.2.0"), "v0.3.0-dev", false},
		{"main fallback", ChannelMain, atom("v0.3.0-dev", "v0.2.0-dev"), "v0.3.0-dev", true},
		{"html", ChannelMain, `<a href="/o/r/releases/tag/v0.3.0-dev">x</a><a href="/o/r/releases/tag/v0.2.0">y</a>`, "v0.2.0", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			channelServer(t, nil, true, c.web)
			r, err := LatestChannel(context.Background(), http.DefaultClient, "o/r", c.ch)
			if err != nil || r.Tag != c.want || r.Fallback != c.fallback {
				t.Fatalf("got %+v, %v; want %s fallback=%v", r, err, c.want, c.fallback)
			}
		})
	}
}

func TestChannelConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rtk.conf")
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := Channel(c); got != ChannelMain {
		t.Fatalf("no file: %s", got)
	}
	if changed, err := SetChannel(c, ChannelMain); err != nil || changed {
		t.Fatalf("default main: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("default channel must not create config")
	}

	if err := os.WriteFile(path, []byte("# old install\nupdate.repo = o/r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, _ = config.Load(path)
	if got := Channel(c); got != ChannelMain {
		t.Fatalf("existing install: %s", got)
	}
	if changed, err := SetChannel(c, ChannelDev); err != nil || !changed {
		t.Fatalf("set dev: changed=%v err=%v", changed, err)
	}
	c2, _ := config.Load(path)
	if Channel(c2) != ChannelDev || c2.Str("update.repo", "") != "o/r" {
		t.Fatal("dev not persisted or other settings lost")
	}

	old := time.Unix(1000000, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if changed, err := SetChannel(c, ChannelDev); err != nil || changed {
		t.Fatalf("same value: changed=%v err=%v", changed, err)
	}
	if fi, _ := os.Stat(path); !fi.ModTime().Equal(old) {
		t.Fatal("unchanged channel rewrote config")
	}
	if _, err := SetChannel(c, "beta"); err == nil {
		t.Fatal("invalid channel accepted")
	}

	// Изменение из другого процесса (CLI) видно демону.
	if _, err := SetChannel(c2, ChannelMain); err != nil {
		t.Fatal(err)
	}
	if got := Channel(c); got != ChannelMain {
		t.Fatalf("external change: %s", got)
	}
}

func TestNewerStableAfterPrerelease(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{
		{"v0.1.25-dev", "v0.1.25", true},
		{"v0.1.25", "v0.1.25-dev", false},
		{"v0.1.26-dev", "v0.1.25", false},
		{"v0.1.25", "v0.1.25", false},
	} {
		if got := Newer(c.cur, c.latest); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.cur, c.latest, got)
		}
	}
}
