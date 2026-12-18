package tgbot

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSendDocumentFileStreamsMultipart(t *testing.T) {
	var gotChat, gotCap, gotFile, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		gotChat = r.FormValue("chat_id")
		gotCap = r.FormValue("caption")
		f, hdr, err := r.FormFile("document")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer f.Close()
		gotFile = hdr.Filename
		b, _ := io.ReadAll(f)
		gotBody = string(b)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	p := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(p, []byte("tar-gz-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &Bot{APIBase: srv.URL, Token: "tok", hc: srv.Client()}
	if err := b.SendDocumentFile(context.Background(), 42, p, "my cap"); err != nil {
		t.Fatal(err)
	}
	if gotChat != "42" || gotCap != "my cap" || gotFile != "backup.tar.gz" || gotBody != "tar-gz-bytes" {
		t.Fatalf("unexpected multipart: chat=%q cap=%q file=%q body=%q", gotChat, gotCap, gotFile, gotBody)
	}
}

func TestSendDocumentFileAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(413)
		_, _ = w.Write([]byte(`{"ok":false,"description":"file too big"}`))
	}))
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "x.bin")
	_ = os.WriteFile(p, []byte("x"), 0o600)
	b := &Bot{APIBase: srv.URL, Token: "tok", hc: srv.Client()}
	err := b.SendDocumentFile(context.Background(), 1, p, "")
	if err == nil || !strings.Contains(err.Error(), "file too big") {
		t.Fatalf("expected API error, got %v", err)
	}
}
