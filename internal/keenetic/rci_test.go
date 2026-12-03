package keenetic

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const logJSON = `{"log":{"2390":{"message":{"level":"Info","label":"I","message":"второе "},"timestamp":"Apr 25 18:11:45","ident":"ndm","id":2390},"2389":{"message":{"level":"Info","label":"I","message":"первое "},"timestamp":"Apr 25 18:11:44","ident":"ndm","id":2389}}}`

func TestParseLogOrder(t *testing.T) {
	ls := ParseLog([]byte(logJSON))
	if len(ls) != 2 || !strings.Contains(ls[0], "первое") || !strings.Contains(ls[1], "второе") {
		t.Fatalf("%v", ls)
	}
}

// Фейковый RCI, как на форуме: GET show/log = 404, POST show/log с once = журнал.
func TestLogFallsThroughVariants(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/rci/show" { // только вариант 2 работает
			w.Write([]byte("[" + logJSON + "]"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	rc := New()
	rc.Base = srv.URL + "/rci"
	lines, via, tried := rc.LogLines(context.Background(), 10)
	if len(lines) != 2 || via != "POST /rci/show [{log}]" {
		t.Fatalf("via=%q lines=%v tried=%v", via, lines, tried)
	}
	if len(tried) != 2 || tried[0].OK || !tried[1].OK {
		t.Fatalf("tried=%v", tried)
	}
}

// components/list: POST -> continued, затем GET до готовности.
func TestComponentsPolling(t *testing.T) {
	var gets int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rci/components/list" && r.Method == "POST":
			w.Write([]byte(`{"continued":true}`))
		case r.URL.Path == "/rci/components/list" && r.Method == "GET":
			if atomic.AddInt32(&gets, 1) < 2 {
				w.Write([]byte(`{"continued":true}`))
				return
			}
			w.Write([]byte(`{"sandbox":"stable","component":{"base":{"installed":"5.1.10"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rc := New()
	rc.Base = srv.URL + "/rci"
	out, via, _ := rc.Components(context.Background())
	if !strings.Contains(string(out), "installed") || !strings.HasPrefix(via, "POST+GET") {
		t.Fatalf("via=%q out=%q", via, out)
	}
}
