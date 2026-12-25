package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/berzz26/svarfuzz/backend/internal/config"
	"github.com/berzz26/svarfuzz/backend/internal/ingest"
	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
	"github.com/google/uuid"
)

const (
	maxUploadVideoBytes = 250 << 20 // 250 MB
	maxUploadAudioBytes = 15 << 20  // 15 MB
)

var (
	audioFileRe     = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.wav$`)
	allowedVideoExt = map[string]bool{
		".mp4":  true,
		".webm": true,
		".mkv":  true,
		".mov":  true,
	}
	allowedOrigins = map[string]bool{
		"http://localhost:5173": true,
		"http://127.0.0.1:5173": true,
		"http://localhost:3000": true,
		"http://127.0.0.1:3000": true,
	}
)

// Server exposes the Slide-Aware Lecture Drill Engine REST + SSE API.
type Server struct {
	cfg        *config.Config
	client     *sarvam.Client
	db         *storage.DB
	pipeline   *ingest.Pipeline
	broker     *Broker
	absDataDir string
	absWebDir  string
	origins    map[string]bool
	mux        *http.ServeMux
}

// NewServer constructs the API server, registers all routes, and optionally serves the built SPA from webDir.
func NewServer(cfg *config.Config, client *sarvam.Client, db *storage.DB, pipe *ingest.Pipeline, webDir string) (*Server, error) {
	absData, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data dir: %w", err)
	}
	for _, sub := range []string{"uploads", "audio", "lectures"} {
		if err := os.MkdirAll(filepath.Join(absData, sub), 0o750); err != nil {
			return nil, fmt.Errorf("create data subdir %s: %w", sub, err)
		}
	}

	origins := make(map[string]bool, len(allowedOrigins)+1)
	for k, v := range allowedOrigins {
		origins[k] = v
	}
	if extra := strings.TrimSpace(os.Getenv("SVARFUZZ_CORS_ORIGIN")); extra != "" {
		origins[extra] = true
	}

	var absWeb string
	if strings.TrimSpace(webDir) != "" {
		if candidate, wErr := filepath.Abs(webDir); wErr == nil {
			if _, statErr := os.Stat(filepath.Join(candidate, "index.html")); statErr == nil {
				absWeb = candidate
			}
		}
	}

	s := &Server{
		cfg:        cfg,
		client:     client,
		db:         db,
		pipeline:   pipe,
		broker:     NewBroker(),
		absDataDir: absData,
		absWebDir:  absWeb,
		origins:    origins,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

// Handler returns the root HTTP handler wrapped with security headers and allow-listed CORS.
func (s *Server) Handler() http.Handler {
	return s.middleware(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/lectures", s.handleListLectures)
	s.mux.HandleFunc("GET /api/lectures/{id}", s.handleGetLecture)
	s.mux.HandleFunc("DELETE /api/lectures/{id}", s.handleDeleteLecture)
	s.mux.HandleFunc("POST /api/lectures/ingest", s.handleIngestLecture)
	s.mux.HandleFunc("GET /api/lectures/{id}/events", s.handleLectureEvents)
	s.mux.HandleFunc("GET /api/lectures/{id}/slides", s.handleListSlides)
	s.mux.HandleFunc("POST /api/lectures/{id}/search", s.handleSearchLecture)
	s.mux.HandleFunc("POST /api/slides/{id}/explain", s.handleExplainSlide)
	s.mux.HandleFunc("POST /api/lectures/{id}/drill/question", s.handleDrillQuestion)
	s.mux.HandleFunc("POST /api/drill/evaluate", s.handleDrillEvaluate)
	s.mux.HandleFunc("GET /api/lectures/{id}/drill/attempts", s.handleListDrillAttempts)

	// Media serving (Range-enabled, path-traversal guarded)
	s.mux.HandleFunc("GET /media/videos/{id}", s.handleMediaVideo)
	s.mux.HandleFunc("GET /media/slides/{id}", s.handleMediaSlide)
	s.mux.HandleFunc("GET /media/audio/{filename}", s.handleMediaAudio)

	if s.absWebDir != "" {
		s.mux.HandleFunc("GET /", s.handleSPA)
	}
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), geolocation=()")

		origin := r.Header.Get("Origin")
		if origin != "" && s.origins[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleListLectures(w http.ResponseWriter, r *http.Request) {
	lectures, err := s.db.ListLectures(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load lectures")
		return
	}
	if lectures == nil {
		lectures = []storage.Lecture{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"lectures": lectures})
}

func (s *Server) handleGetLecture(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	lec, err := s.db.GetLecture(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "lecture not found")
		return
	}
	writeJSON(w, http.StatusOK, lec)
}

func (s *Server) handleDeleteLecture(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	if _, err := s.db.DeleteLecture(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "lecture not found")
		return
	}
	lecDir := filepath.Join(s.absDataDir, "lectures", id.String())
	if safeDir, err := resolveInsideDir(s.absDataDir, lecDir); err == nil {
		_ = os.RemoveAll(safeDir)
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id.String()})
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/media/") {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(filepath.Clean(p), "/")
	if clean != "" && clean != "." {
		candidate := filepath.Join(s.absWebDir, clean)
		if safePath, err := resolveInsideDir(s.absWebDir, candidate); err == nil {
			if fi, statErr := os.Stat(safePath); statErr == nil && !fi.IsDir() {
				http.ServeFile(w, r, safePath)
				return
			}
		}
	}
	http.ServeFile(w, r, filepath.Join(s.absWebDir, "index.html"))
}

// ServingSPA reports whether a built frontend index.html is being served on /.
func (s *Server) ServingSPA() bool {
	return s.absWebDir != ""
}

type slideDTO struct {
	storage.Slide
	ImageURL string `json:"image_url"`
}

func (s *Server) handleListSlides(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	slides, err := s.db.ListSlidesByLecture(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load slides")
		return
	}
	out := make([]slideDTO, 0, len(slides))
	for _, sl := range slides {
		out = append(out, slideDTO{
			Slide:    sl,
			ImageURL: fmt.Sprintf("/media/slides/%d", sl.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"slides": out})
}

func (s *Server) handleIngestLecture(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	lectureID := uuid.New()
	var req ingest.IngestRequest
	req.LectureID = lectureID

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadVideoBytes)
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid or oversized multipart upload")
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing video file field 'file'")
			return
		}
		defer file.Close()

		ext := strings.ToLower(filepath.Ext(filepath.Base(header.Filename)))
		if !allowedVideoExt[ext] {
			writeError(w, http.StatusBadRequest, "unsupported video extension (use .mp4, .webm, .mkv, .mov)")
			return
		}

		dstPath := filepath.Join(s.absDataDir, "uploads", lectureID.String()+ext)
		out, err := os.Create(dstPath)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save uploaded video")
			return
		}
		if _, err := io.Copy(out, file); err != nil {
			_ = out.Close()
			_ = os.Remove(dstPath)
			writeError(w, http.StatusInternalServerError, "failed to write uploaded video")
			return
		}
		_ = out.Close()

		req.SourceType = "upload"
		req.LocalPath = dstPath
		req.Title = strings.TrimSpace(r.FormValue("title"))
		if req.Title == "" {
			req.Title = strings.TrimSuffix(filepath.Base(header.Filename), ext)
		}
		req.Language = strings.TrimSpace(r.FormValue("language"))
	} else {
		var body struct {
			YouTubeURL string `json:"youtube_url"`
			Title      string `json:"title"`
			Language   string `json:"language"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		ytURL := strings.TrimSpace(body.YouTubeURL)
		if !strings.HasPrefix(ytURL, "https://") && !strings.HasPrefix(ytURL, "http://") {
			writeError(w, http.StatusBadRequest, "youtube_url must start with http:// or https://")
			return
		}
		req.SourceType = "youtube"
		req.SourceURL = ytURL
		req.Title = strings.TrimSpace(body.Title)
		req.Language = strings.TrimSpace(body.Language)
	}

	if req.Language == "" {
		req.Language = "en-IN"
	}

	// Publish initial queued event before returning 202.
	s.broker.Publish(ingest.ProgressEvent{
		LectureID: lectureID.String(),
		Stage:     "queued",
		Percent:   0,
		Message:   "Ingestion queued...",
	})

	go func() {
		_, err := s.pipeline.Ingest(context.Background(), req, s.broker.Publish)
		if err != nil {
			s.broker.Publish(ingest.ProgressEvent{
				LectureID: lectureID.String(),
				Stage:     "failed",
				Percent:   0,
				Message:   err.Error(),
			})
		}
		if req.SourceType == "upload" && req.LocalPath != "" {
			_ = os.Remove(req.LocalPath)
		}
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{
		"lecture_id": lectureID.String(),
		"status":     "ingesting",
	})
}

func (s *Server) handleLectureEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, latest, unsub := s.broker.Subscribe(id)
	defer unsub()

	send := func(ev ingest.ProgressEvent) {
		b, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	if latest != nil {
		send(*latest)
		if latest.Stage == "ready" || latest.Stage == "failed" {
			return
		}
	}

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			send(ev)
			if ev.Stage == "ready" || ev.Stage == "failed" {
				return
			}
		}
	}
}

func (s *Server) handleMediaVideo(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	lec, err := s.db.GetLecture(r.Context(), id)
	if err != nil || lec.VideoPath == "" {
		http.NotFound(w, r)
		return
	}
	s.serveSafeFile(w, r, s.absDataDir, lec.VideoPath, "video/mp4")
}

func (s *Server) handleMediaSlide(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid slide id")
		return
	}
	sl, err := s.db.GetSlide(r.Context(), id)
	if err != nil || sl.ImagePath == "" {
		http.NotFound(w, r)
		return
	}
	s.serveSafeFile(w, r, s.absDataDir, sl.ImagePath, "image/jpeg")
}

func (s *Server) handleMediaAudio(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("filename"))
	if !audioFileRe.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid audio filename")
		return
	}
	audioDir := filepath.Join(s.absDataDir, "audio")
	target := filepath.Join(audioDir, name)
	s.serveSafeFile(w, r, audioDir, target, "audio/wav")
}

func (s *Server) serveSafeFile(w http.ResponseWriter, r *http.Request, baseDir, targetPath, contentType string) {
	safePath, err := resolveInsideDir(baseDir, targetPath)
	if err != nil {
		writeError(w, http.StatusForbidden, "forbidden path")
		return
	}
	f, err := os.Open(safePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, filepath.Base(safePath), fi.ModTime(), f)
}

func resolveInsideDir(baseDir, target string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	prefix := absBase + string(filepath.Separator)
	if !strings.HasPrefix(resolved, prefix) {
		return "", fmt.Errorf("path escapes base dir")
	}
	return resolved, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
