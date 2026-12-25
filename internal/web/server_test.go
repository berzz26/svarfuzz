package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestSecurityHeadersAndMethodGuard(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// GET allowed with strict headers
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d want 200", rec.Code)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("missing CSP header")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing nosniff header")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing X-Frame-Options DENY header")
	}

	// POST rejected with 405
	reqPost := httptest.NewRequest(http.MethodPost, "/", nil)
	recPost := httptest.NewRecorder()
	h.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status=%d want 405", recPost.Code)
	}
}

func TestResolveInsideDir(t *testing.T) {
	base := t.TempDir()
	okPath := filepath.Join(base, "tts", "abc.wav")
	if _, err := resolveInsideDir(base, okPath); err != nil {
		t.Fatalf("expected valid path inside base, got %v", err)
	}

	escape := filepath.Join(base, "..", "secret.txt")
	if _, err := resolveInsideDir(base, escape); err == nil {
		t.Fatalf("expected traversal path to be rejected")
	}

	partialPrefix := base + "-evil/file.wav"
	if _, err := resolveInsideDir(base, partialPrefix); err == nil {
		t.Fatalf("expected partial prefix bypass to be rejected")
	}
}
