package storage

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB wraps a pgxpool connection pool with parameterized repository helpers.
type DB struct {
	pool *pgxpool.Pool
}

// EvalRun represents one execution of svarfuzz.
type EvalRun struct {
	ID            uuid.UUID       `json:"id"`
	Name          string          `json:"name"`
	SuiteList     string          `json:"suite_list"`
	ModelLabel    string          `json:"model_label"`
	EndpointMode  string          `json:"endpoint_mode"`
	GitSHA        string          `json:"git_sha"`
	ConfigJSON    json.RawMessage `json:"config_json"`
	Status        string          `json:"status"`
	TotalRequests int             `json:"total_requests"`
	CacheHits     int             `json:"cache_hits"`
	TotalChars    int             `json:"total_chars"`
	StartedAt     time.Time       `json:"started_at"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
}

// TestCase represents a single prompt/mutation in a suite.
type TestCase struct {
	ID           string          `json:"id"`
	Suite        string          `json:"suite"`
	Category     string          `json:"category"`
	LanguageCode string          `json:"language_code"`
	Speaker      string          `json:"speaker"`
	InputText    string          `json:"input_text"`
	ExpectedText string          `json:"expected_text"`
	TagsJSON     json.RawMessage `json:"tags_json"`
	MetadataJSON json.RawMessage `json:"metadata_json"`
}

// EvalResult stores wire-level API telemetry, STT scoring, and FFmpeg DSP metrics for one clip.
type EvalResult struct {
	ID                int64           `json:"id"`
	RunID             uuid.UUID       `json:"run_id"`
	TestCaseID        string          `json:"test_case_id"`
	TakeIndex         int             `json:"take_index"`
	ModelRole         string          `json:"model_role"`
	Endpoint          string          `json:"endpoint"`
	RequestID         string          `json:"request_id"`
	HTTPStatus        int             `json:"http_status"`
	LatencyMS         int64           `json:"latency_ms"`
	TTFTMS            int64           `json:"ttft_ms"`
	ChunkCount        int             `json:"chunk_count"`
	ChunkJitterMS     float64         `json:"chunk_jitter_ms"`
	AudioDurationMS   int64           `json:"audio_duration_ms"`
	RTF               float64         `json:"rtf"`
	WarningsJSON      json.RawMessage `json:"warnings_json"`
	ErrorBody         string          `json:"error_body"`
	RetryAfterSec     int             `json:"retry_after_sec"`
	CacheHit          bool            `json:"cache_hit"`
	AudioSHA256       string          `json:"audio_sha256"`
	AudioPath         string          `json:"audio_path"`
	DecodedOK         bool            `json:"decoded_ok"`
	DecodedCodec      string          `json:"decoded_codec"`
	DecodedSampleRate int             `json:"decoded_sample_rate"`
	TranscriptText    string          `json:"transcript_text"`
	WER               *float64        `json:"wer,omitempty"`
	CER               *float64        `json:"cer,omitempty"`
	TagLeakDetected   bool            `json:"tag_leak_detected"`
	LeakedTermsJSON   json.RawMessage `json:"leaked_terms_json"`
	MeanDB            *float64        `json:"mean_db,omitempty"`
	MaxDB             *float64        `json:"max_db,omitempty"`
	ClippingDetected  bool            `json:"clipping_detected"`
	ExtraMetricsJSON  json.RawMessage `json:"extra_metrics_json"`
}

// AudioWindow stores a single time-sliced loudness measurement for fade curves.
type AudioWindow struct {
	WindowIndex int     `json:"window_index"`
	StartMS     int64   `json:"start_ms"`
	EndMS       int64   `json:"end_ms"`
	MeanDB      float64 `json:"mean_db"`
	MaxDB       float64 `json:"max_db"`
}

// ResultFilter specifies optional filters for listing eval results.
type ResultFilter struct {
	RunID        uuid.UUID
	Suite        string
	Category     string
	LanguageCode string
	LeaksOnly    bool
	WarningsOnly bool
	ClippingOnly bool
	ErrorsOnly   bool
}

// ResultWithCase joins an eval_results row with its parent test_cases metadata.
type ResultWithCase struct {
	EvalResult
	Suite        string          `json:"suite"`
	Category     string          `json:"category"`
	LanguageCode string          `json:"language_code"`
	Speaker      string          `json:"speaker"`
	InputText    string          `json:"input_text"`
	ExpectedText string          `json:"expected_text"`
	TagsJSON     json.RawMessage `json:"tags_json"`
	MetadataJSON json.RawMessage `json:"metadata_json"`
}

// Open connects to PostgreSQL and verifies connectivity with Ping.
func Open(ctx context.Context, databaseURL string) (*DB, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &DB{pool: pool}, nil
}

// Close releases all pooled database connections.
func (db *DB) Close() {
	if db.pool != nil {
		db.pool.Close()
	}
}

// Migrate applies any unapplied embedded SQL migrations in sorted filename order.
// Safe to run repeatedly (idempotent).
func (db *DB) Migrate(ctx context.Context) ([]string, error) {
	if _, err := db.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`); err != nil {
		return nil, fmt.Errorf("ensure schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var applied []string
	for _, name := range names {
		var exists bool
		if err := db.pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = $1)`, name,
		).Scan(&exists); err != nil {
			return applied, fmt.Errorf("check migration %s: %w", name, err)
		}
		if exists {
			continue
		}

		sqlBytes, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return applied, fmt.Errorf("read migration %s: %w", name, err)
		}

		tx, err := db.pool.Begin(ctx)
		if err != nil {
			return applied, fmt.Errorf("begin migration tx %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("exec migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return applied, fmt.Errorf("record migration %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return applied, fmt.Errorf("commit migration %s: %w", name, err)
		}
		applied = append(applied, name)
	}
	return applied, nil
}

// CreateRun inserts a new eval_runs row and returns its UUID.
func (db *DB) CreateRun(ctx context.Context, r EvalRun) (uuid.UUID, error) {
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	if r.Status == "" {
		r.Status = "running"
	}
	cfgJSON := defaultJSON(r.ConfigJSON, "{}")
	_, err := db.pool.Exec(ctx, `
		INSERT INTO eval_runs (id, name, suite_list, model_label, endpoint_mode, git_sha, config_json, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, r.ID, r.Name, r.SuiteList, r.ModelLabel, r.EndpointMode, r.GitSHA, cfgJSON, r.Status)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert eval_run: %w", err)
	}
	return r.ID, nil
}

// FinishRun updates completion status and aggregate counters on eval_runs.
func (db *DB) FinishRun(ctx context.Context, runID uuid.UUID, status string, totalReq, cacheHits, totalChars int) error {
	_, err := db.pool.Exec(ctx, `
		UPDATE eval_runs
		SET status = $2,
		    total_requests = $3,
		    cache_hits = $4,
		    total_chars = $5,
		    finished_at = NOW()
		WHERE id = $1
	`, runID, status, totalReq, cacheHits, totalChars)
	if err != nil {
		return fmt.Errorf("finish eval_run: %w", err)
	}
	return nil
}

// UpsertTestCase inserts or updates a test case definition.
func (db *DB) UpsertTestCase(ctx context.Context, tc TestCase) error {
	tagsJSON := defaultJSON(tc.TagsJSON, "[]")
	metaJSON := defaultJSON(tc.MetadataJSON, "{}")
	_, err := db.pool.Exec(ctx, `
		INSERT INTO test_cases (id, suite, category, language_code, speaker, input_text, expected_text, tags_json, metadata_json)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO UPDATE SET
			suite         = EXCLUDED.suite,
			category      = EXCLUDED.category,
			language_code = EXCLUDED.language_code,
			speaker       = EXCLUDED.speaker,
			input_text    = EXCLUDED.input_text,
			expected_text = EXCLUDED.expected_text,
			tags_json     = EXCLUDED.tags_json,
			metadata_json = EXCLUDED.metadata_json
	`, tc.ID, tc.Suite, tc.Category, tc.LanguageCode, tc.Speaker, tc.InputText, tc.ExpectedText, tagsJSON, metaJSON)
	if err != nil {
		return fmt.Errorf("upsert test_case %s: %w", tc.ID, err)
	}
	return nil
}

// InsertResult inserts a single eval_results row and returns its generated id.
func (db *DB) InsertResult(ctx context.Context, r EvalResult) (int64, error) {
	warningsJSON := defaultJSON(r.WarningsJSON, "[]")
	leakedJSON := defaultJSON(r.LeakedTermsJSON, "[]")
	extraJSON := defaultJSON(r.ExtraMetricsJSON, "{}")

	var id int64
	err := db.pool.QueryRow(ctx, `
		INSERT INTO eval_results (
			run_id, test_case_id, take_index, model_role, endpoint, request_id,
			http_status, latency_ms, ttft_ms, chunk_count, chunk_jitter_ms,
			audio_duration_ms, rtf, warnings_json, error_body, retry_after_sec,
			cache_hit, audio_sha256, audio_path, decoded_ok, decoded_codec,
			decoded_sample_rate, transcript_text, wer, cer, tag_leak_detected,
			leaked_terms_json, mean_db, max_db, clipping_detected, extra_metrics_json
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11,
			$12, $13, $14, $15, $16,
			$17, $18, $19, $20, $21,
			$22, $23, $24, $25, $26,
			$27, $28, $29, $30, $31
		) RETURNING id
	`,
		r.RunID, r.TestCaseID, r.TakeIndex, r.ModelRole, r.Endpoint, r.RequestID,
		r.HTTPStatus, r.LatencyMS, r.TTFTMS, r.ChunkCount, r.ChunkJitterMS,
		r.AudioDurationMS, r.RTF, warningsJSON, r.ErrorBody, r.RetryAfterSec,
		r.CacheHit, r.AudioSHA256, r.AudioPath, r.DecodedOK, r.DecodedCodec,
		r.DecodedSampleRate, r.TranscriptText, r.WER, r.CER, r.TagLeakDetected,
		leakedJSON, r.MeanDB, r.MaxDB, r.ClippingDetected, extraJSON,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert eval_result: %w", err)
	}
	return id, nil
}

// InsertAudioWindows batch-inserts windowed loudness rows for an eval_results record.
func (db *DB) InsertAudioWindows(ctx context.Context, resultID int64, windows []AudioWindow) error {
	if len(windows) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, w := range windows {
		batch.Queue(`
			INSERT INTO audio_windows (result_id, window_index, start_ms, end_ms, mean_db, max_db)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, resultID, w.WindowIndex, w.StartMS, w.EndMS, w.MeanDB, w.MaxDB)
	}
	br := db.pool.SendBatch(ctx, batch)
	defer br.Close()
	for i := 0; i < len(windows); i++ {
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("insert audio_window %d: %w", i, err)
		}
	}
	return nil
}

// ListRuns returns recent eval_runs ordered newest first.
func (db *DB) ListRuns(ctx context.Context, limit int) ([]EvalRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := db.pool.Query(ctx, `
		SELECT id, name, suite_list, model_label, endpoint_mode, git_sha, config_json,
		       status, total_requests, cache_hits, total_chars, started_at, finished_at
		FROM eval_runs
		ORDER BY started_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("query eval_runs: %w", err)
	}
	defer rows.Close()

	var runs []EvalRun
	for rows.Next() {
		var r EvalRun
		if err := rows.Scan(
			&r.ID, &r.Name, &r.SuiteList, &r.ModelLabel, &r.EndpointMode, &r.GitSHA,
			&r.ConfigJSON, &r.Status, &r.TotalRequests, &r.CacheHits, &r.TotalChars,
			&r.StartedAt, &r.FinishedAt,
		); err != nil {
			return nil, fmt.Errorf("scan eval_run: %w", err)
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// GetRun returns a single eval_runs row by ID.
func (db *DB) GetRun(ctx context.Context, runID uuid.UUID) (*EvalRun, error) {
	var r EvalRun
	err := db.pool.QueryRow(ctx, `
		SELECT id, name, suite_list, model_label, endpoint_mode, git_sha, config_json,
		       status, total_requests, cache_hits, total_chars, started_at, finished_at
		FROM eval_runs
		WHERE id = $1
	`, runID).Scan(
		&r.ID, &r.Name, &r.SuiteList, &r.ModelLabel, &r.EndpointMode, &r.GitSHA,
		&r.ConfigJSON, &r.Status, &r.TotalRequests, &r.CacheHits, &r.TotalChars,
		&r.StartedAt, &r.FinishedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("get eval_run %s: %w", runID, err)
	}
	return &r, nil
}

// GetLatestRun returns the most recently started eval_run, or nil if none exist.
func (db *DB) GetLatestRun(ctx context.Context) (*EvalRun, error) {
	runs, err := db.ListRuns(ctx, 1)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, nil
	}
	return &runs[0], nil
}

// ListResults returns eval_results joined with test_cases matching the parameterized filter.
func (db *DB) ListResults(ctx context.Context, f ResultFilter) ([]ResultWithCase, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT er.id, er.run_id, er.test_case_id, er.take_index, er.model_role, er.endpoint,
		       er.request_id, er.http_status, er.latency_ms, er.ttft_ms, er.chunk_count,
		       er.chunk_jitter_ms, er.audio_duration_ms, er.rtf, er.warnings_json,
		       er.error_body, er.retry_after_sec, er.cache_hit, er.audio_sha256, er.audio_path,
		       er.decoded_ok, er.decoded_codec, er.decoded_sample_rate, er.transcript_text,
		       er.wer, er.cer, er.tag_leak_detected, er.leaked_terms_json,
		       er.mean_db, er.max_db, er.clipping_detected, er.extra_metrics_json,
		       tc.suite, tc.category, tc.language_code, tc.speaker, tc.input_text,
		       tc.expected_text, tc.tags_json, tc.metadata_json
		FROM eval_results er
		JOIN test_cases tc ON tc.id = er.test_case_id
		WHERE er.run_id = $1
		  AND ($2 = '' OR tc.suite = $2)
		  AND ($3 = '' OR tc.category = $3)
		  AND ($4 = '' OR tc.language_code = $4)
		  AND (NOT $5 OR er.tag_leak_detected = TRUE)
		  AND (NOT $6 OR (jsonb_typeof(er.warnings_json) = 'array' AND jsonb_array_length(er.warnings_json) > 0))
		  AND (NOT $7 OR er.clipping_detected = TRUE)
		  AND (NOT $8 OR er.http_status <> 200)
		ORDER BY tc.suite, er.test_case_id, er.take_index
	`, f.RunID, f.Suite, f.Category, f.LanguageCode, f.LeaksOnly, f.WarningsOnly, f.ClippingOnly, f.ErrorsOnly)
	if err != nil {
		return nil, fmt.Errorf("list eval_results: %w", err)
	}
	defer rows.Close()

	var out []ResultWithCase
	for rows.Next() {
		var r ResultWithCase
		if err := rows.Scan(
			&r.ID, &r.RunID, &r.TestCaseID, &r.TakeIndex, &r.ModelRole, &r.Endpoint,
			&r.RequestID, &r.HTTPStatus, &r.LatencyMS, &r.TTFTMS, &r.ChunkCount,
			&r.ChunkJitterMS, &r.AudioDurationMS, &r.RTF, &r.WarningsJSON,
			&r.ErrorBody, &r.RetryAfterSec, &r.CacheHit, &r.AudioSHA256, &r.AudioPath,
			&r.DecodedOK, &r.DecodedCodec, &r.DecodedSampleRate, &r.TranscriptText,
			&r.WER, &r.CER, &r.TagLeakDetected, &r.LeakedTermsJSON,
			&r.MeanDB, &r.MaxDB, &r.ClippingDetected, &r.ExtraMetricsJSON,
			&r.Suite, &r.Category, &r.LanguageCode, &r.Speaker, &r.InputText,
			&r.ExpectedText, &r.TagsJSON, &r.MetadataJSON,
		); err != nil {
			return nil, fmt.Errorf("scan result_with_case: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetResultByID fetches a single eval_result joined with its test_case metadata.
func (db *DB) GetResultByID(ctx context.Context, id int64) (*ResultWithCase, error) {
	var r ResultWithCase
	err := db.pool.QueryRow(ctx, `
		SELECT er.id, er.run_id, er.test_case_id, er.take_index, er.model_role, er.endpoint,
		       er.request_id, er.http_status, er.latency_ms, er.ttft_ms, er.chunk_count,
		       er.chunk_jitter_ms, er.audio_duration_ms, er.rtf, er.warnings_json,
		       er.error_body, er.retry_after_sec, er.cache_hit, er.audio_sha256, er.audio_path,
		       er.decoded_ok, er.decoded_codec, er.decoded_sample_rate, er.transcript_text,
		       er.wer, er.cer, er.tag_leak_detected, er.leaked_terms_json,
		       er.mean_db, er.max_db, er.clipping_detected, er.extra_metrics_json,
		       tc.suite, tc.category, tc.language_code, tc.speaker, tc.input_text,
		       tc.expected_text, tc.tags_json, tc.metadata_json
		FROM eval_results er
		JOIN test_cases tc ON tc.id = er.test_case_id
		WHERE er.id = $1
	`, id).Scan(
		&r.ID, &r.RunID, &r.TestCaseID, &r.TakeIndex, &r.ModelRole, &r.Endpoint,
		&r.RequestID, &r.HTTPStatus, &r.LatencyMS, &r.TTFTMS, &r.ChunkCount,
		&r.ChunkJitterMS, &r.AudioDurationMS, &r.RTF, &r.WarningsJSON,
		&r.ErrorBody, &r.RetryAfterSec, &r.CacheHit, &r.AudioSHA256, &r.AudioPath,
		&r.DecodedOK, &r.DecodedCodec, &r.DecodedSampleRate, &r.TranscriptText,
		&r.WER, &r.CER, &r.TagLeakDetected, &r.LeakedTermsJSON,
		&r.MeanDB, &r.MaxDB, &r.ClippingDetected, &r.ExtraMetricsJSON,
		&r.Suite, &r.Category, &r.LanguageCode, &r.Speaker, &r.InputText,
		&r.ExpectedText, &r.TagsJSON, &r.MetadataJSON,
	)
	if err != nil {
		return nil, fmt.Errorf("get eval_result %d: %w", id, err)
	}
	return &r, nil
}

// GetAudioWindowsForRun returns all windowed loudness measurements for a run grouped by result_id.
func (db *DB) GetAudioWindowsForRun(ctx context.Context, runID uuid.UUID) (map[int64][]AudioWindow, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT aw.result_id, aw.window_index, aw.start_ms, aw.end_ms, aw.mean_db, aw.max_db
		FROM audio_windows aw
		JOIN eval_results er ON er.id = aw.result_id
		WHERE er.run_id = $1
		ORDER BY aw.result_id, aw.window_index
	`, runID)
	if err != nil {
		return nil, fmt.Errorf("query audio_windows for run: %w", err)
	}
	defer rows.Close()

	grouped := make(map[int64][]AudioWindow)
	for rows.Next() {
		var resultID int64
		var w AudioWindow
		if err := rows.Scan(&resultID, &w.WindowIndex, &w.StartMS, &w.EndMS, &w.MeanDB, &w.MaxDB); err != nil {
			return nil, fmt.Errorf("scan audio_window: %w", err)
		}
		grouped[resultID] = append(grouped[resultID], w)
	}
	return grouped, rows.Err()
}

func defaultJSON(raw json.RawMessage, fallback string) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(fallback)
	}
	return raw
}
