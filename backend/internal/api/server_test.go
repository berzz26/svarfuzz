package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/berzz26/svarfuzz/backend/internal/ingest"
)

func TestCORSAndSecurityHeaders(t *testing.T) {
	s := &Server{
		origins: map[string]bool{"http://localhost:5173": true},
	}
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Allowed origin
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Errorf("expected allowed ACAO header")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing nosniff header")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing X-Frame-Options header")
	}

	// Disallowed origin
	reqEvil := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	reqEvil.Header.Set("Origin", "https://evil.example")
	recEvil := httptest.NewRecorder()
	h.ServeHTTP(recEvil, reqEvil)
	if recEvil.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("disallowed origin must not receive ACAO header")
	}
}

func TestResolveInsideDirBlocksEscape(t *testing.T) {
	base := t.TempDir()
	ok := filepath.Join(base, "audio", "a.wav")
	if _, err := resolveInsideDir(base, ok); err != nil {
		t.Fatalf("expected ok path, got %v", err)
	}
	if _, err := resolveInsideDir(base, filepath.Join(base, "..", "secret")); err == nil {
		t.Fatalf("expected ../ escape to fail")
	}
	if _, err := resolveInsideDir(base, base+"-evil/file.wav"); err == nil {
		t.Fatalf("expected partial prefix bypass to fail")
	}
}

func TestBrokerPublishSubscribe(t *testing.T) {
	b := NewBroker()
	ch, latest, unsub := b.Subscribe("lec-1")
	defer unsub()
	if latest != nil {
		t.Fatalf("expected nil latest initially")
	}

	want := ingest.ProgressEvent{LectureID: "lec-1", Stage: "slides", Percent: 30, Message: "Extracting"}
	b.Publish(want)

	got := <-ch
	if got.Stage != want.Stage || got.Percent != want.Percent {
		t.Fatalf("got %+v want %+v", got, want)
	}
}
