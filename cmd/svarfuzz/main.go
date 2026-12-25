package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/berzz26/svarfuzz/internal/cache"
	"github.com/berzz26/svarfuzz/internal/config"
	"github.com/berzz26/svarfuzz/internal/ratelimit"
	"github.com/berzz26/svarfuzz/internal/sarvam"
	"github.com/berzz26/svarfuzz/internal/storage"
	"github.com/berzz26/svarfuzz/internal/suites"
	"github.com/berzz26/svarfuzz/internal/web"
	"github.com/google/uuid"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	ctx := context.Background()
	switch os.Args[1] {
	case "smoke":
		if err := runSmoke(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "smoke failed: %v\n", err)
			os.Exit(1)
		}
	case "migrate":
		if err := runMigrate(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "migrate failed: %v\n", err)
			os.Exit(1)
		}
	case "list-runs":
		if err := runListRuns(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "list-runs failed: %v\n", err)
			os.Exit(1)
		}
	case "run":
		if err := runEval(ctx, os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "run failed: %v\n", err)
			os.Exit(1)
		}
	case "inspect":
		if err := runInspect(ctx, os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "inspect failed: %v\n", err)
			os.Exit(1)
		}
	case "serve":
		if err := runServe(ctx, os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "serve failed: %v\n", err)
			os.Exit(1)
		}
	case "-h", "--help", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("svarfuzz — Adversarial Chaos & Telemetry Harness for Sarvam's Preview TTS Model")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  svarfuzz smoke        Run 4-call connectivity smoke test (Preview REST, Preview Stream, Flash REST, Saaras STT)")
	fmt.Println("  svarfuzz migrate      Apply PostgreSQL schema migrations (idempotent)")
	fmt.Println("  svarfuzz list-runs    List recent evaluation runs from PostgreSQL")
	fmt.Println("  svarfuzz run [flags]      Execute chaos test suites (suite1, suite5, all)")
	fmt.Println("  svarfuzz inspect [flags]  Print a terminal breakdown of a run's results")
	fmt.Println("  svarfuzz serve [flags]    Launch the Audio Bug Explorer web UI (default http://127.0.0.1:8080)")
	fmt.Println()
	fmt.Println("Upcoming subcommand (Phase 4): report")
}

func runMigrate(ctx context.Context) error {
	dbURL := config.LoadDatabaseURL()
	db, err := storage.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()

	applied, err := db.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Println("migrations: already up to date")
		return nil
	}
	for _, name := range applied {
		fmt.Printf("applied migration: %s\n", name)
	}
	return nil
}

func runListRuns(ctx context.Context) error {
	dbURL := config.LoadDatabaseURL()
	db, err := storage.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()

	runs, err := db.ListRuns(ctx, 20)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Println("No runs recorded yet.")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tSUITES\tMODEL\tSTATUS\tREQS\tCACHE_HITS\tCHARS\tSTARTED_AT")
	for _, r := range runs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%s\n",
			r.ID, r.Name, r.SuiteList, r.ModelLabel, r.Status,
			r.TotalRequests, r.CacheHits, r.TotalChars, r.StartedAt.Format("2006-01-02 15:04:05Z"))
	}
	return w.Flush()
}

func runEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	suiteSpec := fs.String("suite", "all", "suite to execute (all, suite1, suite5, or comma-separated list)")
	name := fs.String("name", "", "optional human-readable run name")
	maxRequests := fs.Int64("max-requests", ratelimit.DefaultMaxRequests, "hard stop after N live API requests")
	maxChars := fs.Int64("max-chars", ratelimit.DefaultMaxChars, "hard stop after N live TTS characters")
	rps := fs.Float64("rps", ratelimit.DefaultRPS, "token-bucket requests per second")
	concurrency := fs.Int("concurrency", 1, "number of concurrent workers")
	dryRun := fs.Bool("dry-run", false, "print exact call count & cache hits and exit with 0 API calls")
	offlineRescore := fs.Bool("offline-rescore", false, "re-score cached audio only (0 API credits)")
	noCache := fs.Bool("no-cache", false, "bypass local SHA-256 disk cache")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *maxRequests <= 0 {
		return fmt.Errorf("--max-requests must be > 0")
	}
	if *maxChars <= 0 {
		return fmt.Errorf("--max-chars must be > 0")
	}
	if *rps <= 0 {
		return fmt.Errorf("--rps must be > 0")
	}
	if *concurrency <= 0 || *concurrency > 16 {
		return fmt.Errorf("--concurrency must be between 1 and 16")
	}

	reg := suites.NewDefaultRegistry("datasets")
	selected, err := reg.Resolve(*suiteSpec)
	if err != nil {
		return err
	}

	runName := *name
	if runName == "" {
		runName = "run-" + *suiteSpec
	}

	cacheDir := os.Getenv("SVARFUZZ_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = config.DefaultCacheDir
	}
	store, err := cache.NewStore(cacheDir)
	if err != nil {
		return err
	}

	opts := suites.RunOptions{
		Suites:         selected,
		RunName:        runName,
		MaxRequests:    *maxRequests,
		MaxChars:       *maxChars,
		RPS:            *rps,
		Concurrency:    *concurrency,
		DryRun:         *dryRun,
		OfflineRescore: *offlineRescore,
		NoCache:        *noCache,
	}

	fmt.Println("=== svarfuzz Run Configuration ===")
	fmt.Printf("  model_label     : %s\n", config.PreviewModelLabel)
	fmt.Printf("  run_name        : %s\n", runName)
	fmt.Printf("  suite           : %s\n", *suiteSpec)
	fmt.Printf("  max_requests    : %d\n", *maxRequests)
	fmt.Printf("  max_chars       : %d\n", *maxChars)
	fmt.Printf("  rps             : %.2f\n", *rps)
	fmt.Printf("  concurrency     : %d\n", *concurrency)
	fmt.Printf("  dry_run         : %v\n", *dryRun)
	fmt.Printf("  offline_rescore : %v\n", *offlineRescore)
	fmt.Printf("  no_cache        : %v\n", *noCache)
	fmt.Println()

	if *dryRun {
		runner := suites.NewRunner(nil, nil, store, nil)
		dr, err := runner.DryRun(opts)
		if err != nil {
			return err
		}
		fmt.Println("=== Dry-Run Projection (0 live API calls sent) ===")
		fmt.Printf("  suites          : %s\n", strings.Join(dr.Suites, ", "))
		fmt.Printf("  total_cases     : %d\n", dr.TotalCases)
		fmt.Printf("  cached_tts_hits : %d\n", dr.CachedTTS)
		fmt.Printf("  uncached_tts    : %d\n", dr.UncachedTTS)
		fmt.Printf("  live_tts_chars  : %d\n", dr.LiveTTSChars)
		fmt.Printf("  est_live_stt    : %d\n", dr.EstLiveSTT)
		fmt.Printf("  est_total_calls : %d\n", dr.UncachedTTS+dr.EstLiveSTT)
		return nil
	}

	dbURL := config.LoadDatabaseURL()
	db, err := storage.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Migrate(ctx); err != nil {
		return err
	}

	var cfg *config.Config
	var client *sarvam.Client
	if !*offlineRescore {
		cfg, err = config.Load()
		if err != nil {
			return err
		}
		client = sarvam.NewClient(cfg.BaseURL, cfg.APIKey, sarvam.DefaultHTTPTimeout)
	}

	runner := suites.NewRunner(cfg, client, store, db)
	res, err := runner.Execute(ctx, opts)
	if err != nil {
		return err
	}

	fmt.Println("=== Run Complete ===")
	fmt.Printf("  run_id          : %s\n", res.RunID)
	fmt.Printf("  status          : %s\n", res.Status)
	fmt.Printf("  completed       : %d / %d (skipped=%d)\n", res.Completed, res.TotalCases, res.Skipped)
	fmt.Printf("  live_requests   : %d (cache_hits=%d, live_chars=%d)\n", res.LiveRequests, res.CacheHits, res.LiveChars)
	fmt.Printf("  findings        : tag_leaks=%d warnings=%d clipping=%d\n", res.TagLeaks, res.WarningsCount, res.ClipCount)
	return nil
}

func runInspect(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	rawRunID := fs.String("run-id", "", "UUID of run to inspect (defaults to latest)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	db, err := storage.Open(ctx, config.LoadDatabaseURL())
	if err != nil {
		return err
	}
	defer db.Close()

	var run *storage.EvalRun
	if *rawRunID != "" {
		id, err := uuid.Parse(*rawRunID)
		if err != nil {
			return fmt.Errorf("invalid --run-id: %w", err)
		}
		run, err = db.GetRun(ctx, id)
		if err != nil {
			return err
		}
	} else {
		run, err = db.GetLatestRun(ctx)
		if err != nil {
			return err
		}
	}
	if run == nil {
		fmt.Println("No runs recorded yet.")
		return nil
	}

	results, err := db.ListResults(ctx, storage.ResultFilter{RunID: run.ID})
	if err != nil {
		return err
	}

	fmt.Printf("Run: %s (%s) | status=%s | total=%d\n\n", run.Name, run.ID, run.Status, len(results))
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "CASE_ID\tHTTP\tLAT\tDUR\tRTF\tMEAN_DB\tMAX_DB\tFLAGS\tTRANSCRIPT")
	for _, r := range results {
		meanStr, maxStr := "-", "-"
		if r.MeanDB != nil {
			meanStr = fmt.Sprintf("%.1f", *r.MeanDB)
		}
		if r.MaxDB != nil {
			maxStr = fmt.Sprintf("%.1f", *r.MaxDB)
		}
		var flags []string
		if r.TagLeakDetected {
			flags = append(flags, "LEAK")
		}
		var warns []string
		if json.Unmarshal(r.WarningsJSON, &warns) == nil && len(warns) > 0 {
			flags = append(flags, fmt.Sprintf("WARN(%d)", len(warns)))
		}
		if r.ClippingDetected {
			flags = append(flags, "CLIP")
		}
		flagStr := "-"
		if len(flags) > 0 {
			flagStr = strings.Join(flags, ",")
		}
		tr := strings.TrimSpace(r.TranscriptText)
		if len([]rune(tr)) > 42 {
			tr = string([]rune(tr)[:42]) + "..."
		}
		fmt.Fprintf(w, "%s\t%d\t%dms\t%dms\t%.2f\t%s\t%s\t%s\t%s\n",
			r.TestCaseID, r.HTTPStatus, r.LatencyMS, r.AudioDurationMS, r.RTF, meanStr, maxStr, flagStr, tr)
	}
	return w.Flush()
}

func runServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "listen address (default localhost-only)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	db, err := storage.Open(ctx, config.LoadDatabaseURL())
	if err != nil {
		return err
	}
	defer db.Close()

	cacheDir := os.Getenv("SVARFUZZ_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = config.DefaultCacheDir
	}

	srv, err := web.NewServer(db, cacheDir)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	fmt.Printf("svarfuzz Audio Bug Explorer listening on http://%s\n", *addr)
	fmt.Printf("  Overview       : http://%s/\n", *addr)
	fmt.Printf("  Audio Explorer : http://%s/clips\n", *addr)
	return httpServer.ListenAndServe()
}

func runSmoke(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(cfg.CacheDir, 0o750); err != nil {
		return fmt.Errorf("create cache dir: %w", err)
	}

	client := sarvam.NewClient(cfg.BaseURL, cfg.APIKey, sarvam.DefaultHTTPTimeout)

	const (
		smokeText    = "<happy> Hello! Welcome to our audio telemetry smoke test."
		smokeLang    = "en-IN"
		smokeSpeaker = "aparna_en_companion"
	)

	fmt.Println("=== svarfuzz Phase 0 Smoke Test (4 live calls) ===")
	fmt.Println()

	// 1. Preview TTS REST
	fmt.Printf("[1/4] %s — REST (/text-to-speech)\n", config.PreviewModelLabel)
	previewREST, err := client.SynthesizeREST(ctx, sarvam.TTSRequest{
		Model:            cfg.PreviewTTSModel,
		Text:             smokeText,
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "wav",
	})
	if err != nil {
		return fmt.Errorf("preview REST: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | b64_len=%d | decoded_bytes=%d | warnings=%v\n",
		previewREST.HTTPStatus, previewREST.LatencyMS, previewREST.RequestID,
		previewREST.Base64Length, len(previewREST.AudioBytes), previewREST.Warnings)
	if previewREST.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", previewREST.ErrorBody)
	}
	if sarvam.IsFatalStatus(previewREST.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", previewREST.HTTPStatus)
	}

	var smokeClipPath string
	if previewREST.HTTPStatus == 200 && len(previewREST.AudioBytes) > 0 {
		smokeClipPath = filepath.Join(cfg.CacheDir, "smoke_preview.wav")
		if err := os.WriteFile(smokeClipPath, previewREST.AudioBytes, 0o640); err != nil {
			return fmt.Errorf("save smoke clip: %w", err)
		}
		fmt.Printf("      saved clip -> %s\n", smokeClipPath)
	}
	fmt.Println()

	// 2. Preview TTS HTTP Stream
	fmt.Printf("[2/4] %s — HTTP Stream (/text-to-speech/stream)\n", config.PreviewModelLabel)
	previewStream, err := client.SynthesizeStream(ctx, sarvam.TTSRequest{
		Model:            cfg.PreviewTTSModel,
		Text:             smokeText,
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "mp3",
	})
	if err != nil {
		return fmt.Errorf("preview Stream: %w", err)
	}
	fmt.Printf("      HTTP %d | ttft=%dms | total=%dms | chunks=%d | jitter=%.2fms | bytes=%d | x-tts-warnings=%v\n",
		previewStream.HTTPStatus, previewStream.TTFTMS, previewStream.LatencyMS,
		previewStream.ChunkCount, previewStream.ChunkJitterMS, len(previewStream.AudioBytes), previewStream.Warnings)
	if previewStream.HTTPStatus == 400 {
		fmt.Printf("      note: HTTP 400 on /stream (streaming may be disabled on this account): %s\n", previewStream.ErrorBody)
	} else if previewStream.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", previewStream.ErrorBody)
	}
	if sarvam.IsFatalStatus(previewStream.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", previewStream.HTTPStatus)
	}
	fmt.Println()

	// 3. Baseline TTS (bulbul:v4-flash) REST
	fmt.Printf("[3/4] %s — REST Baseline (/text-to-speech)\n", cfg.DisplayModel(cfg.BaselineTTS))
	flashREST, err := client.SynthesizeREST(ctx, sarvam.TTSRequest{
		Model:            cfg.BaselineTTS,
		Text:             "Hello! Welcome to our audio telemetry smoke test.",
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "wav",
	})
	if err != nil {
		return fmt.Errorf("baseline REST: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | b64_len=%d | decoded_bytes=%d | warnings=%v\n",
		flashREST.HTTPStatus, flashREST.LatencyMS, flashREST.RequestID,
		flashREST.Base64Length, len(flashREST.AudioBytes), flashREST.Warnings)
	if flashREST.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", flashREST.ErrorBody)
	}
	if sarvam.IsFatalStatus(flashREST.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", flashREST.HTTPStatus)
	}
	fmt.Println()

	// 4. Saaras STT Round-Trip (feeding back the saved Preview TTS clip)
	fmt.Printf("[4/4] %s — REST STT Round-Trip (/speech-to-text)\n", cfg.STTModel)
	if len(previewREST.AudioBytes) == 0 {
		fmt.Println("      skipped: no Preview TTS audio bytes available from step [1/4]")
		return nil
	}

	sttRes, err := client.TranscribeREST(ctx, sarvam.STTRequest{
		Model:        cfg.STTModel,
		Mode:         "verbatim",
		LanguageCode: smokeLang,
		Filename:     filepath.Base(smokeClipPath),
		AudioBytes:   previewREST.AudioBytes,
	})
	if err != nil {
		return fmt.Errorf("saaras STT: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | detected_lang=%q\n",
		sttRes.HTTPStatus, sttRes.LatencyMS, sttRes.RequestID, sttRes.LanguageCode)
	if sttRes.Transcript != "" {
		fmt.Printf("      transcript=%q\n", strings.TrimSpace(sttRes.Transcript))
	}
	if sttRes.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", sttRes.ErrorBody)
	}

	fmt.Println()
	fmt.Println("=== Smoke test complete ===")
	return nil
}
