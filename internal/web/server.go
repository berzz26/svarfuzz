package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/berzz26/svarfuzz/internal/storage"
	"github.com/google/uuid"
)

//go:embed templates/*.html static/*
var embeddedAssets embed.FS

// Server serves the lightweight Audio Bug Explorer UI directly from PostgreSQL and local disk cache.
type Server struct {
	db          *storage.DB
	absCacheDir string
	templates   map[string]*template.Template
	staticFS    fs.FS
	mux         *http.ServeMux
}

// NewServer constructs the web UI HTTP server.
func NewServer(db *storage.DB, cacheDir string) (*Server, error) {
	if cacheDir == "" {
		cacheDir = "./cache"
	}
	absCache, err := filepath.Abs(cacheDir)
	if err != nil {
		return nil, fmt.Errorf("resolve cache dir: %w", err)
	}

	tmpls := make(map[string]*template.Template)
	for _, name := range []string{"overview.html", "clips.html"} {
		t, err := template.ParseFS(embeddedAssets, "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		tmpls[name] = t
	}

	staticSub, err := fs.Sub(embeddedAssets, "static")
	if err != nil {
		return nil, fmt.Errorf("sub static fs: %w", err)
	}

	s := &Server{
		db:          db,
		absCacheDir: absCache,
		templates:   tmpls,
		staticFS:    staticSub,
		mux:         http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

// Handler returns the root HTTP handler wrapped with strict security headers and method filtering.
func (s *Server) Handler() http.Handler {
	return securityHeaders(s.mux)
}

func (s *Server) routes() {
	s.mux.HandleFunc("/", s.handleOverview)
	s.mux.HandleFunc("/clips", s.handleClips)
	s.mux.HandleFunc("/audio/", s.handleAudio)
	s.mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(s.staticFS))))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; media-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cache-Control", "no-store")

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type suiteSummary struct {
	Suite      string
	Total      int
	OK200      int
	Non200     int
	Leaks      int
	Warnings   int
	Clipping   int
	AvgLatency int64
	AvgRTF     float64
}

type overviewData struct {
	Runs          []storage.EvalRun
	ActiveRun     *storage.EvalRun
	TotalCases    int
	TagLeaks      int
	Warnings      int
	Clipping      int
	Errors        int
	AvgLatencyMS  int64
	AvgRTF        float64
	SuiteRows     []suiteSummary
	HasRun        bool
}

type clipView struct {
	storage.ResultWithCase
	WarningsList  []string
	LeakedList    []string
	LoudnessSVG   template.HTML
	HasFadeDrift  bool
	FadeDriftDB   string
	MeanDBText    string
	MaxDBText     string
	WERText       string
	CERText       string
	RTFText       string
	SanitizedCurl string
	HasAudio      bool
}

type clipsData struct {
	Runs      []storage.EvalRun
	ActiveRun *storage.EvalRun
	Clips     []clipView
	Suites    []string
	Langs     []string
	Filter    clipFilterView
	HasRun    bool
}

type clipFilterView struct {
	RunID        string
	Suite        string
	Lang         string
	LeaksOnly    bool
	WarningsOnly bool
	ClippingOnly bool
	ErrorsOnly   bool
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	runs, err := s.db.ListRuns(ctx, 20)
	if err != nil {
		http.Error(w, "Failed to load runs", http.StatusInternalServerError)
		return
	}

	data := overviewData{Runs: runs}
	active, err := s.resolveActiveRun(ctx, r.URL.Query().Get("run_id"), runs)
	if err != nil || active == nil {
		s.render(w, "overview.html", data)
		return
	}
	data.ActiveRun = active
	data.HasRun = true

	results, err := s.db.ListResults(ctx, storage.ResultFilter{RunID: active.ID})
	if err != nil {
		http.Error(w, "Failed to load results", http.StatusInternalServerError)
		return
	}

	bySuite := make(map[string]*suiteSummary)
	var latSum int64
	var rtfSum float64
	var rtfCnt int

	for _, res := range results {
		data.TotalCases++
		latSum += res.LatencyMS
		if res.RTF > 0 {
			rtfSum += res.RTF
			rtfCnt++
		}
		warns := parseStringSlice(res.WarningsJSON)
		if res.TagLeakDetected {
			data.TagLeaks++
		}
		if len(warns) > 0 {
			data.Warnings++
		}
		if res.ClippingDetected {
			data.Clipping++
		}
		if res.HTTPStatus != 200 {
			data.Errors++
		}

		ss, ok := bySuite[res.Suite]
		if !ok {
			ss = &suiteSummary{Suite: res.Suite}
			bySuite[res.Suite] = ss
		}
		ss.Total++
		ss.AvgLatency += res.LatencyMS
		if res.HTTPStatus == 200 {
			ss.OK200++
		} else {
			ss.Non200++
		}
		if res.TagLeakDetected {
			ss.Leaks++
		}
		if len(warns) > 0 {
			ss.Warnings++
		}
		if res.ClippingDetected {
			ss.Clipping++
		}
		if res.RTF > 0 {
			ss.AvgRTF += res.RTF
		}
	}

	if data.TotalCases > 0 {
		data.AvgLatencyMS = latSum / int64(data.TotalCases)
	}
	if rtfCnt > 0 {
		data.AvgRTF = rtfSum / float64(rtfCnt)
	}

	for _, ss := range bySuite {
		if ss.Total > 0 {
			ss.AvgLatency /= int64(ss.Total)
		}
		if ss.OK200 > 0 {
			ss.AvgRTF /= float64(ss.OK200)
		}
		data.SuiteRows = append(data.SuiteRows, *ss)
	}
	sort.Slice(data.SuiteRows, func(i, j int) bool {
		return data.SuiteRows[i].Suite < data.SuiteRows[j].Suite
	})

	s.render(w, "overview.html", data)
}

func (s *Server) handleClips(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runs, err := s.db.ListRuns(ctx, 20)
	if err != nil {
		http.Error(w, "Failed to load runs", http.StatusInternalServerError)
		return
	}

	q := r.URL.Query()
	fv := clipFilterView{
		RunID:        strings.TrimSpace(q.Get("run_id")),
		Suite:        strings.TrimSpace(q.Get("suite")),
		Lang:         strings.TrimSpace(q.Get("lang")),
		LeaksOnly:    q.Get("leaks") == "1",
		WarningsOnly: q.Get("warnings") == "1",
		ClippingOnly: q.Get("clipping") == "1",
		ErrorsOnly:   q.Get("errors") == "1",
	}

	data := clipsData{Runs: runs, Filter: fv}
	active, err := s.resolveActiveRun(ctx, fv.RunID, runs)
	if err != nil || active == nil {
		s.render(w, "clips.html", data)
		return
	}
	data.ActiveRun = active
	data.Filter.RunID = active.ID.String()
	data.HasRun = true

	// Fetch unfiltered list once to populate dropdown facets.
	allForRun, err := s.db.ListResults(ctx, storage.ResultFilter{RunID: active.ID})
	if err == nil {
		suiteSet := make(map[string]bool)
		langSet := make(map[string]bool)
		for _, item := range allForRun {
			suiteSet[item.Suite] = true
			langSet[item.LanguageCode] = true
		}
		for k := range suiteSet {
			data.Suites = append(data.Suites, k)
		}
		for k := range langSet {
			data.Langs = append(data.Langs, k)
		}
		sort.Strings(data.Suites)
		sort.Strings(data.Langs)
	}

	results, err := s.db.ListResults(ctx, storage.ResultFilter{
		RunID:        active.ID,
		Suite:        fv.Suite,
		LanguageCode: fv.Lang,
		LeaksOnly:    fv.LeaksOnly,
		WarningsOnly: fv.WarningsOnly,
		ClippingOnly: fv.ClippingOnly,
		ErrorsOnly:   fv.ErrorsOnly,
	})
	if err != nil {
		http.Error(w, "Failed to load clips", http.StatusInternalServerError)
		return
	}

	windowsMap, err := s.db.GetAudioWindowsForRun(ctx, active.ID)
	if err != nil {
		windowsMap = make(map[int64][]storage.AudioWindow)
	}

	for _, res := range results {
		ws := windowsMap[res.ID]
		drift, hasDrift := ComputeFadeDriftDB(ws)
		cv := clipView{
			ResultWithCase: res,
			WarningsList:   parseStringSlice(res.WarningsJSON),
			LeakedList:     parseStringSlice(res.LeakedTermsJSON),
			LoudnessSVG:    BuildLoudnessSVG(ws, 420, 110),
			HasFadeDrift:   hasDrift,
			FadeDriftDB:    fmt.Sprintf("%+.1f dB", drift),
			RTFText:        fmt.Sprintf("%.2fx", res.RTF),
			SanitizedCurl:  BuildSanitizedCurl(res),
			HasAudio:       res.DecodedOK && res.AudioPath != "",
		}
		if res.MeanDB != nil {
			cv.MeanDBText = fmt.Sprintf("%.1f dB", *res.MeanDB)
		} else {
			cv.MeanDBText = "—"
		}
		if res.MaxDB != nil {
			cv.MaxDBText = fmt.Sprintf("%.1f dB", *res.MaxDB)
		} else {
			cv.MaxDBText = "—"
		}
		if res.WER != nil {
			cv.WERText = fmt.Sprintf("%.2f", *res.WER)
		} else {
			cv.WERText = "—"
		}
		if res.CER != nil {
			cv.CERText = fmt.Sprintf("%.2f", *res.CER)
		} else {
			cv.CERText = "—"
		}
		data.Clips = append(data.Clips, cv)
	}

	s.render(w, "clips.html", data)
}

func (s *Server) handleAudio(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimPrefix(r.URL.Path, "/audio/")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid audio id", http.StatusBadRequest)
		return
	}

	res, err := s.db.GetResultByID(r.Context(), id)
	if err != nil || res.AudioPath == "" {
		http.NotFound(w, r)
		return
	}

	safePath, err := resolveInsideDir(s.absCacheDir, res.AudioPath)
	if err != nil {
		http.Error(w, "Forbidden audio path", http.StatusForbidden)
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

	w.Header().Set("Content-Type", contentTypeForExt(filepath.Ext(safePath)))
	http.ServeContent(w, r, filepath.Base(safePath), fi.ModTime(), f)
}

func (s *Server) resolveActiveRun(_ interface{}, rawRunID string, runs []storage.EvalRun) (*storage.EvalRun, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	if rawRunID != "" {
		parsed, err := uuid.Parse(rawRunID)
		if err == nil {
			for i := range runs {
				if runs[i].ID == parsed {
					return &runs[i], nil
				}
			}
		}
	}
	return &runs[0], nil
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	t, ok := s.templates[name]
	if !ok {
		http.Error(w, "Template missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.Execute(w, data); err != nil {
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
	}
}

func resolveInsideDir(absBase, target string) (string, error) {
	resolved, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	prefix := absBase + string(filepath.Separator)
	if !strings.HasPrefix(resolved, prefix) {
		return "", fmt.Errorf("path escapes cache dir")
	}
	return resolved, nil
}

func contentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".opus", ".ogg":
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

func parseStringSlice(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}
