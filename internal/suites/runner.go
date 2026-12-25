package suites

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/berzz26/svarfuzz/internal/audio"
	"github.com/berzz26/svarfuzz/internal/cache"
	"github.com/berzz26/svarfuzz/internal/config"
	"github.com/berzz26/svarfuzz/internal/ratelimit"
	"github.com/berzz26/svarfuzz/internal/sarvam"
	"github.com/berzz26/svarfuzz/internal/scoring"
	"github.com/berzz26/svarfuzz/internal/storage"
	"github.com/google/uuid"
)

// Runner orchestrates dry-runs, cached replays, offline rescoring, and live API suite runs.
type Runner struct {
	cfg    *config.Config
	client *sarvam.Client
	cache  *cache.Store
	db     *storage.DB
}

// NewRunner constructs a suite Runner. cfg/client/db may be nil for DryRun mode.
func NewRunner(cfg *config.Config, client *sarvam.Client, store *cache.Store, db *storage.DB) *Runner {
	return &Runner{
		cfg:    cfg,
		client: client,
		cache:  store,
		db:     db,
	}
}

// RunOptions controls execution behavior and credit-protection limits.
type RunOptions struct {
	Suites         []Suite
	RunName        string
	MaxRequests    int64
	MaxChars       int64
	RPS            float64
	Concurrency    int
	DryRun         bool
	OfflineRescore bool
	NoCache        bool
}

// DryRunSummary reports exact projected API usage before spending a single credit.
type DryRunSummary struct {
	Suites       []string
	TotalCases   int
	CachedTTS    int
	UncachedTTS  int
	LiveTTSChars int
	EstLiveSTT   int
}

// RunSummary reports completed run telemetry.
type RunSummary struct {
	RunID         uuid.UUID
	Status        string
	TotalCases    int
	Completed     int
	Skipped       int
	LiveRequests  int64
	CacheHits     int64
	LiveChars     int64
	TagLeaks      int64
	WarningsCount int64
	ClipCount     int64
}

func (r *Runner) resolveModelID(role string) string {
	if r.cfg == nil {
		return role
	}
	if role == "baseline" {
		return r.cfg.BaselineTTS
	}
	return r.cfg.PreviewTTSModel
}

func (r *Runner) sttModelName() string {
	if r.cfg != nil && r.cfg.STTModel != "" {
		return r.cfg.STTModel
	}
	return config.DefaultSTTModel
}

func (r *Runner) buildCacheKey(c Case) (string, error) {
	return cache.ComputeTTSKey(cache.TTSCacheKey{
		ModelRole:    c.ModelRole,
		Endpoint:     c.Endpoint,
		Text:         c.InputText,
		LanguageCode: c.LanguageCode,
		Speaker:      c.Speaker,
		SampleRate:   c.SampleRate,
		Codec:        c.Codec,
		TakeIndex:    c.TakeIndex,
	})
}

// DryRun inspects local cache state and reports exact projected API calls and chars (0 API calls).
func (r *Runner) DryRun(opts RunOptions) (*DryRunSummary, error) {
	summary := &DryRunSummary{}
	for _, s := range opts.Suites {
		summary.Suites = append(summary.Suites, s.Name())
		cases, err := s.Cases()
		if err != nil {
			return nil, err
		}
		for _, c := range cases {
			summary.TotalCases++
			key, err := r.buildCacheKey(c)
			if err != nil {
				return nil, err
			}
			var ttsHit bool
			var audioSHA string
			if !opts.NoCache && r.cache != nil {
				meta, _, _, hit, err := r.cache.GetTTS(key)
				if err == nil && hit {
					ttsHit = true
					audioSHA = meta.AudioSHA256
				}
			}
			if ttsHit {
				summary.CachedTTS++
			} else {
				summary.UncachedTTS++
				summary.LiveTTSChars += utf8.RuneCountInString(c.InputText)
			}

			if c.NeedsSTT {
				sttHit := false
				if !opts.NoCache && r.cache != nil && audioSHA != "" {
					sttKey := cache.ComputeSTTKey(audioSHA, r.sttModelName(), c.STTMode, c.LanguageCode)
					if _, hit, err := r.cache.GetSTT(sttKey); err == nil && hit {
						sttHit = true
					}
				}
				if !sttHit {
					summary.EstLiveSTT++
				}
			}
		}
	}
	return summary, nil
}

// Execute runs all selected suites with rate limiting, caching, FFmpeg forensics, optional STT,
// and Postgres persistence.
func (r *Runner) Execute(parentCtx context.Context, opts RunOptions) (*RunSummary, error) {
	if r.db == nil {
		return nil, errors.New("database handle is required for Execute")
	}
	if !opts.OfflineRescore && (r.cfg == nil || r.client == nil) {
		return nil, errors.New("sarvam client and config are required for live runs")
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 1
	}

	var allCases []Case
	var suiteNames []string
	for _, s := range opts.Suites {
		suiteNames = append(suiteNames, s.Name())
		cs, err := s.Cases()
		if err != nil {
			return nil, err
		}
		allCases = append(allCases, cs...)
	}

	suiteList := strings.Join(suiteNames, ",")
	runName := opts.RunName
	if runName == "" {
		runName = "run-" + suiteList
	}

	cfgBytes, _ := json.Marshal(map[string]any{
		"max_requests":    opts.MaxRequests,
		"max_chars":       opts.MaxChars,
		"rps":             opts.RPS,
		"concurrency":     opts.Concurrency,
		"offline_rescore": opts.OfflineRescore,
		"no_cache":        opts.NoCache,
	})

	runID, err := r.db.CreateRun(parentCtx, storage.EvalRun{
		Name:         runName,
		SuiteList:    suiteList,
		ModelLabel:   config.PreviewModelLabel,
		EndpointMode: "rest",
		ConfigJSON:   cfgBytes,
		Status:       "running",
	})
	if err != nil {
		return nil, err
	}

	// Upsert all test case definitions first so foreign keys always exist.
	for _, c := range allCases {
		tagsJSON, _ := json.Marshal(c.Tags)
		metaJSON, _ := json.Marshal(c.Metadata)
		if err := r.db.UpsertTestCase(parentCtx, storage.TestCase{
			ID:           c.ID,
			Suite:        c.Suite,
			Category:     c.Category,
			LanguageCode: c.LanguageCode,
			Speaker:      c.Speaker,
			InputText:    c.InputText,
			ExpectedText: c.ExpectedText,
			TagsJSON:     tagsJSON,
			MetadataJSON: metaJSON,
		}); err != nil {
			return nil, err
		}
	}

	guard, ctx := ratelimit.NewGuard(parentCtx, ratelimit.Config{
		RPS:         opts.RPS,
		MaxRequests: opts.MaxRequests,
		MaxChars:    opts.MaxChars,
	})

	summary := &RunSummary{
		RunID:      runID,
		Status:     "completed",
		TotalCases: len(allCases),
	}

	var completed, skipped, cacheHits, tagLeaks, warningsCnt, clipCnt atomic.Int64
	var budgetHit atomic.Bool

	workCh := make(chan Case, len(allCases))
	for _, c := range allCases {
		workCh <- c
	}
	close(workCh)

	var wg sync.WaitGroup
	for i := 0; i < opts.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range workCh {
				if ctx.Err() != nil || budgetHit.Load() {
					skipped.Add(1)
					continue
				}
				res, wasCacheHit, wasSkipped, err := r.processCase(ctx, guard, runID, c, opts)
				if err != nil {
					if errors.Is(err, ratelimit.ErrBudgetExceeded) {
						budgetHit.Store(true)
						skipped.Add(1)
						continue
					}
					if errors.Is(err, ratelimit.ErrFatalAPIStatus) {
						skipped.Add(1)
						continue
					}
					fmt.Printf("  [ERR] %s: %v\n", c.ID, err)
					skipped.Add(1)
					continue
				}
				if wasSkipped {
					skipped.Add(1)
					continue
				}
				if wasCacheHit {
					cacheHits.Add(1)
				}
				if res.TagLeakDetected {
					tagLeaks.Add(1)
				}
				if len(res.WarningsJSON) > 2 && string(res.WarningsJSON) != "null" {
					warningsCnt.Add(1)
				}
				if res.ClippingDetected {
					clipCnt.Add(1)
				}
				done := completed.Add(1)
				printCaseProgress(done, int64(len(allCases)), c, res, wasCacheHit)
			}
		}()
	}
	wg.Wait()

	liveReq, liveChars := guard.Stats()
	if guard.FatalErr() != nil {
		summary.Status = "aborted_fatal"
	} else if budgetHit.Load() {
		summary.Status = "aborted_budget"
	}
	summary.Completed = int(completed.Load())
	summary.Skipped = int(skipped.Load())
	summary.LiveRequests = liveReq
	summary.CacheHits = cacheHits.Load()
	summary.LiveChars = liveChars
	summary.TagLeaks = tagLeaks.Load()
	summary.WarningsCount = warningsCnt.Load()
	summary.ClipCount = clipCnt.Load()

	if err := r.db.FinishRun(parentCtx, runID, summary.Status, int(liveReq), int(summary.CacheHits), int(liveChars)); err != nil {
		return summary, err
	}
	return summary, nil
}

func (r *Runner) processCase(
	ctx context.Context,
	guard *ratelimit.Guard,
	runID uuid.UUID,
	c Case,
	opts RunOptions,
) (*storage.EvalResult, bool, bool, error) {
	key, err := r.buildCacheKey(c)
	if err != nil {
		return nil, false, false, err
	}

	var meta *cache.TTSCacheEntry
	var audioBytes []byte
	var audioPath string
	var ttsHit bool

	if !opts.NoCache && r.cache != nil {
		meta, audioBytes, audioPath, ttsHit, err = r.cache.GetTTS(key)
		if err != nil {
			return nil, false, false, err
		}
	}

	if !ttsHit {
		if opts.OfflineRescore {
			return nil, false, true, nil
		}
		charCount := utf8.RuneCountInString(c.InputText)
		if err := guard.Acquire(ctx, charCount); err != nil {
			return nil, false, false, err
		}

		req := sarvam.TTSRequest{
			Model:            r.resolveModelID(c.ModelRole),
			Text:             c.InputText,
			LanguageCode:     c.LanguageCode,
			Speaker:          c.Speaker,
			SpeechSampleRate: c.SampleRate,
			OutputAudioCodec: c.Codec,
		}

		var entry cache.TTSCacheEntry
		entry.Codec = c.Codec
		entry.CreatedAt = time.Now().UTC()

		err := guard.DoWithRetry(ctx, 2, func(callCtx context.Context) (int, int, error) {
			if c.Endpoint == "stream" {
				sr, callErr := r.client.SynthesizeStream(callCtx, req)
				if callErr != nil {
					return 0, 0, callErr
				}
				entry.RequestID = sr.RequestID
				entry.HTTPStatus = sr.HTTPStatus
				entry.LatencyMS = sr.LatencyMS
				entry.TTFTMS = sr.TTFTMS
				entry.ChunkCount = sr.ChunkCount
				entry.ChunkJitterMS = sr.ChunkJitterMS
				entry.Warnings = sr.Warnings
				entry.ErrorBody = sr.ErrorBody
				entry.RetryAfterSec = sr.RetryAfterSec
				audioBytes = sr.AudioBytes
				return sr.HTTPStatus, sr.RetryAfterSec, nil
			}
			rr, callErr := r.client.SynthesizeREST(callCtx, req)
			if callErr != nil {
				return 0, 0, callErr
			}
			entry.RequestID = rr.RequestID
			entry.HTTPStatus = rr.HTTPStatus
			entry.LatencyMS = rr.LatencyMS
			entry.Warnings = rr.Warnings
			entry.ErrorBody = rr.ErrorBody
			entry.RetryAfterSec = rr.RetryAfterSec
			audioBytes = rr.AudioBytes
			return rr.HTTPStatus, rr.RetryAfterSec, nil
		})
		if err != nil {
			return nil, false, false, err
		}

		ext := c.Codec
		if ext == "" {
			ext = "wav"
		}
		savedPath, saveErr := r.cache.PutTTS(key, ext, entry, audioBytes)
		if saveErr != nil {
			return nil, false, false, saveErr
		}
		entry.AudioSHA256 = cache.HashBytes(audioBytes)
		meta = &entry
		audioPath = savedPath
	}

	var warningsJSON json.RawMessage
	if len(meta.Warnings) == 0 {
		warningsJSON = json.RawMessage("[]")
	} else {
		warningsJSON, _ = json.Marshal(meta.Warnings)
	}
	res := storage.EvalResult{
		RunID:         runID,
		TestCaseID:    c.ID,
		TakeIndex:     c.TakeIndex,
		ModelRole:     c.ModelRole,
		Endpoint:      c.Endpoint,
		RequestID:     meta.RequestID,
		HTTPStatus:    meta.HTTPStatus,
		LatencyMS:     meta.LatencyMS,
		TTFTMS:        meta.TTFTMS,
		ChunkCount:    meta.ChunkCount,
		ChunkJitterMS: meta.ChunkJitterMS,
		WarningsJSON:  warningsJSON,
		ErrorBody:     r.sanitizeEmbargo(meta.ErrorBody),
		RetryAfterSec: meta.RetryAfterSec,
		CacheHit:      ttsHit,
		AudioSHA256:   meta.AudioSHA256,
		AudioPath:     audioPath,
	}

	var windows []storage.AudioWindow
	if meta.HTTPStatus == 200 && audioPath != "" {
		if pr, err := audio.Probe(ctx, audioPath); err == nil && pr != nil {
			res.DecodedOK = pr.DecodedOK
			res.DecodedCodec = pr.CodecName
			res.DecodedSampleRate = pr.SampleRate
			res.AudioDurationMS = pr.DurationMS
			if pr.DurationMS > 0 {
				res.RTF = float64(meta.LatencyMS) / float64(pr.DurationMS)
			}
		}
		if res.DecodedOK {
			if vol, err := audio.DetectVolume(ctx, audioPath); err == nil && vol != nil {
				meanDB := vol.MeanDB
				maxDB := vol.MaxDB
				res.MeanDB = &meanDB
				res.MaxDB = &maxDB
				res.ClippingDetected = vol.ClippingDetected
			}
			if ws, err := audio.ExtractWindows(ctx, audioPath, audio.DefaultWindowMS); err == nil {
				for _, w := range ws {
					windows = append(windows, storage.AudioWindow{
						WindowIndex: w.WindowIndex,
						StartMS:     w.StartMS,
						EndMS:       w.EndMS,
						MeanDB:      w.MeanDB,
						MaxDB:       w.MaxDB,
					})
				}
			}
		}
	}

	if c.NeedsSTT && meta.HTTPStatus == 200 && len(audioBytes) > 0 {
		sttKey := cache.ComputeSTTKey(meta.AudioSHA256, r.sttModelName(), c.STTMode, c.LanguageCode)
		var sttEntry *cache.STTCacheEntry
		var sttHit bool
		if !opts.NoCache && r.cache != nil {
			sttEntry, sttHit, _ = r.cache.GetSTT(sttKey)
		}
		if !sttHit && !opts.OfflineRescore {
			if err := guard.Acquire(ctx, 0); err != nil {
				return nil, ttsHit, false, err
			}
			var se cache.STTCacheEntry
			err := guard.DoWithRetry(ctx, 2, func(callCtx context.Context) (int, int, error) {
				sr, callErr := r.client.TranscribeREST(callCtx, sarvam.STTRequest{
					Model:        r.sttModelName(),
					Mode:         c.STTMode,
					LanguageCode: c.LanguageCode,
					Filename:     "clip." + meta.AudioExt,
					AudioBytes:   audioBytes,
				})
				if callErr != nil {
					return 0, 0, callErr
				}
				se = cache.STTCacheEntry{
					RequestID:    sr.RequestID,
					HTTPStatus:   sr.HTTPStatus,
					LatencyMS:    sr.LatencyMS,
					Transcript:   sr.Transcript,
					LanguageCode: sr.LanguageCode,
					ErrorBody:    sr.ErrorBody,
					CreatedAt:    time.Now().UTC(),
				}
				return sr.HTTPStatus, sr.RetryAfterSec, nil
			})
			if err != nil {
				return nil, ttsHit, false, err
			}
			_ = r.cache.PutSTT(sttKey, se)
			sttEntry = &se
		}

		if sttEntry != nil && sttEntry.HTTPStatus == 200 {
			res.TranscriptText = sttEntry.Transcript
			wer := scoring.WER(c.ExpectedText, sttEntry.Transcript)
			cer := scoring.CER(c.ExpectedText, sttEntry.Transcript)
			res.WER = &wer
			res.CER = &cer
			leaked, terms := scoring.DetectTagLeak(c.ExpectedText, sttEntry.Transcript)
			res.TagLeakDetected = leaked
			if len(terms) > 0 {
				res.LeakedTermsJSON, _ = json.Marshal(terms)
			}
		}
	}

	resultID, err := r.db.InsertResult(ctx, res)
	if err != nil {
		return nil, ttsHit, false, err
	}
	if len(windows) > 0 {
		if err := r.db.InsertAudioWindows(ctx, resultID, windows); err != nil {
			return nil, ttsHit, false, err
		}
	}
	return &res, ttsHit, false, nil
}

func (r *Runner) sanitizeEmbargo(s string) string {
	if s == "" {
		return ""
	}
	secretModel := ""
	if r.cfg != nil && r.cfg.PreviewTTSModel != "" {
		secretModel = r.cfg.PreviewTTSModel
	} else {
		secretModel = strings.TrimSpace(os.Getenv("SARVAM_TTS_PREVIEW_MODEL"))
	}
	if secretModel == "" {
		return s
	}
	lower := strings.ToLower(s)
	needle := strings.ToLower(secretModel)
	if !strings.Contains(lower, needle) {
		return s
	}
	var out strings.Builder
	idx := 0
	for {
		pos := strings.Index(lower[idx:], needle)
		if pos < 0 {
			out.WriteString(s[idx:])
			break
		}
		out.WriteString(s[idx : idx+pos])
		out.WriteString(config.PreviewModelLabel)
		idx += pos + len(needle)
	}
	return out.String()
}

func printCaseProgress(done, total int64, c Case, res *storage.EvalResult, cacheHit bool) {
	var flags []string
	if cacheHit {
		flags = append(flags, "CACHE")
	}
	if res.TagLeakDetected {
		flags = append(flags, "LEAK:"+string(res.LeakedTermsJSON))
	}
	if len(res.WarningsJSON) > 2 && string(res.WarningsJSON) != "null" {
		flags = append(flags, "WARN")
	}
	if res.ClippingDetected && res.MaxDB != nil {
		flags = append(flags, fmt.Sprintf("CLIP(%.1fdB)", *res.MaxDB))
	}
	if res.HTTPStatus != 200 {
		flags = append(flags, fmt.Sprintf("HTTP_%d", res.HTTPStatus))
	}
	flagStr := "OK"
	if len(flags) > 0 {
		flagStr = strings.Join(flags, " ")
	}
	fmt.Printf("  [%02d/%02d] %s/%s | %dms | dur=%dms | %s\n",
		done, total, c.Suite, c.ID, res.LatencyMS, res.AudioDurationMS, flagStr)
}
