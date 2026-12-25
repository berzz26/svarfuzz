package storage

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB wraps a pgxpool connection pool with parameterized pgvector repository helpers.
type DB struct {
	pool *pgxpool.Pool
}

// Lecture represents an ingested technical lecture video.
type Lecture struct {
	ID          uuid.UUID `json:"id"`
	Title       string    `json:"title"`
	SourceType  string    `json:"source_type"`
	SourceURL   string    `json:"source_url"`
	VideoPath   string    `json:"video_path"`
	Language    string    `json:"language"`
	DurationSec float64   `json:"duration_sec"`
	SlideCount  int       `json:"slide_count"`
	Status      string    `json:"status"`
	ErrorMsg    string    `json:"error_msg"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Slide represents one scene-change keyframe aligned with OCR Markdown, STT transcript, and a 768-dim vector.
type Slide struct {
	ID             int64     `json:"id"`
	LectureID      uuid.UUID `json:"lecture_id"`
	SlideIndex     int       `json:"slide_index"`
	StartSec       float64   `json:"start_sec"`
	EndSec         float64   `json:"end_sec"`
	ImagePath      string    `json:"image_path"`
	OCRMarkdown    string    `json:"ocr_markdown"`
	TranscriptText string    `json:"transcript_text"`
	CombinedText   string    `json:"combined_text"`
	CreatedAt      time.Time `json:"created_at"`
}

// SlideSearchResult wraps a Slide with its cosine similarity score from pgvector HNSW search.
type SlideSearchResult struct {
	Slide
	Similarity float64 `json:"similarity"`
}

// DrillAttempt stores a single voice/text recall drill graded by Sarvam Prism.
type DrillAttempt struct {
	ID             int64           `json:"id"`
	LectureID      uuid.UUID       `json:"lecture_id"`
	SlideID        int64           `json:"slide_id"`
	Question       string          `json:"question"`
	ExpectedPoints string          `json:"expected_points"`
	UserTranscript string          `json:"user_transcript"`
	PrismProbsJSON json.RawMessage `json:"prism_probs_json"`
	Verdict        string          `json:"verdict"`
	CreatedAt      time.Time       `json:"created_at"`
}

// CachedExplanation stores a generated regional code-mixed explanation and its Bulbul WAV path.
type CachedExplanation struct {
	ID              int64     `json:"id"`
	SlideID         int64     `json:"slide_id"`
	LanguageCode    string    `json:"language_code"`
	ExplanationText string    `json:"explanation_text"`
	AudioPath       string    `json:"audio_path"`
	CreatedAt       time.Time `json:"created_at"`
}

// Open connects to PostgreSQL and pings the server.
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

// Close closes the connection pool.
func (db *DB) Close() {
	if db.pool != nil {
		db.pool.Close()
	}
}

// Migrate applies any unapplied embedded SQL migrations idempotently.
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
			return applied, fmt.Errorf("begin tx %s: %w", name, err)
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

// CreateLecture inserts a new lecture record.
func (db *DB) CreateLecture(ctx context.Context, l Lecture) (*Lecture, error) {
	if l.ID == uuid.Nil {
		l.ID = uuid.New()
	}
	if l.Status == "" {
		l.Status = "queued"
	}
	if l.Language == "" {
		l.Language = "en-IN"
	}
	err := db.pool.QueryRow(ctx, `
		INSERT INTO lectures (id, title, source_type, source_url, video_path, language, duration_sec, slide_count, status, error_msg)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at, updated_at
	`, l.ID, l.Title, l.SourceType, l.SourceURL, l.VideoPath, l.Language, l.DurationSec, l.SlideCount, l.Status, l.ErrorMsg,
	).Scan(&l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert lecture: %w", err)
	}
	return &l, nil
}

// UpdateLectureStatus updates status, duration, slide count, video path, title, and error message.
func (db *DB) UpdateLectureStatus(ctx context.Context, id uuid.UUID, status, title, videoPath string, durationSec float64, slideCount int, errMsg string) error {
	_, err := db.pool.Exec(ctx, `
		UPDATE lectures
		SET status = $2,
		    title = CASE WHEN $3 <> '' THEN $3 ELSE title END,
		    video_path = CASE WHEN $4 <> '' THEN $4 ELSE video_path END,
		    duration_sec = CASE WHEN $5 > 0 THEN $5 ELSE duration_sec END,
		    slide_count = CASE WHEN $6 > 0 THEN $6 ELSE slide_count END,
		    error_msg = $7,
		    updated_at = NOW()
		WHERE id = $1
	`, id, status, title, videoPath, durationSec, slideCount, errMsg)
	if err != nil {
		return fmt.Errorf("update lecture %s: %w", id, err)
	}
	return nil
}

// GetLecture returns a single lecture by ID.
func (db *DB) GetLecture(ctx context.Context, id uuid.UUID) (*Lecture, error) {
	var l Lecture
	err := db.pool.QueryRow(ctx, `
		SELECT id, title, source_type, source_url, video_path, language, duration_sec, slide_count, status, error_msg, created_at, updated_at
		FROM lectures WHERE id = $1
	`, id).Scan(&l.ID, &l.Title, &l.SourceType, &l.SourceURL, &l.VideoPath, &l.Language, &l.DurationSec, &l.SlideCount, &l.Status, &l.ErrorMsg, &l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("get lecture %s: %w", id, err)
	}
	return &l, nil
}

// ListLectures returns all lectures ordered newest first.
func (db *DB) ListLectures(ctx context.Context) ([]Lecture, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT id, title, source_type, source_url, video_path, language, duration_sec, slide_count, status, error_msg, created_at, updated_at
		FROM lectures
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list lectures: %w", err)
	}
	defer rows.Close()
	var out []Lecture
	for rows.Next() {
		var l Lecture
		if err := rows.Scan(&l.ID, &l.Title, &l.SourceType, &l.SourceURL, &l.VideoPath, &l.Language, &l.DurationSec, &l.SlideCount, &l.Status, &l.ErrorMsg, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan lecture: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// DeleteLecture removes a lecture row (cascading slides, attempts, and explanations).
func (db *DB) DeleteLecture(ctx context.Context, id uuid.UUID) (string, error) {
	var videoPath string
	err := db.pool.QueryRow(ctx, `
		DELETE FROM lectures WHERE id = $1 RETURNING video_path
	`, id).Scan(&videoPath)
	if err != nil {
		return "", fmt.Errorf("delete lecture %s: %w", id, err)
	}
	return videoPath, nil
}

// UpsertSlide inserts or updates a slide and its optional 768-dim pgvector embedding.
func (db *DB) UpsertSlide(ctx context.Context, s Slide, embedding []float32) (int64, error) {
	var vecParam *string
	if len(embedding) > 0 {
		lit := formatVector(embedding)
		vecParam = &lit
	}
	var id int64
	err := db.pool.QueryRow(ctx, `
		INSERT INTO slides (lecture_id, slide_index, start_sec, end_sec, image_path, ocr_markdown, transcript_text, combined_text, embedding)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::vector)
		ON CONFLICT (lecture_id, slide_index) DO UPDATE SET
			start_sec       = EXCLUDED.start_sec,
			end_sec         = EXCLUDED.end_sec,
			image_path      = EXCLUDED.image_path,
			ocr_markdown    = EXCLUDED.ocr_markdown,
			transcript_text = EXCLUDED.transcript_text,
			combined_text   = EXCLUDED.combined_text,
			embedding       = COALESCE(EXCLUDED.embedding, slides.embedding)
		RETURNING id
	`, s.LectureID, s.SlideIndex, s.StartSec, s.EndSec, s.ImagePath, s.OCRMarkdown, s.TranscriptText, s.CombinedText, vecParam,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert slide %d: %w", s.SlideIndex, err)
	}
	return id, nil
}

// ListSlidesByLecture returns all slides for a lecture in chronological order.
func (db *DB) ListSlidesByLecture(ctx context.Context, lectureID uuid.UUID) ([]Slide, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT id, lecture_id, slide_index, start_sec, end_sec, image_path, ocr_markdown, transcript_text, combined_text, created_at
		FROM slides
		WHERE lecture_id = $1
		ORDER BY slide_index ASC
	`, lectureID)
	if err != nil {
		return nil, fmt.Errorf("list slides: %w", err)
	}
	defer rows.Close()
	var out []Slide
	for rows.Next() {
		var s Slide
		if err := rows.Scan(&s.ID, &s.LectureID, &s.SlideIndex, &s.StartSec, &s.EndSec, &s.ImagePath, &s.OCRMarkdown, &s.TranscriptText, &s.CombinedText, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan slide: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetSlide returns a single slide by primary key.
func (db *DB) GetSlide(ctx context.Context, slideID int64) (*Slide, error) {
	var s Slide
	err := db.pool.QueryRow(ctx, `
		SELECT id, lecture_id, slide_index, start_sec, end_sec, image_path, ocr_markdown, transcript_text, combined_text, created_at
		FROM slides WHERE id = $1
	`, slideID).Scan(&s.ID, &s.LectureID, &s.SlideIndex, &s.StartSec, &s.EndSec, &s.ImagePath, &s.OCRMarkdown, &s.TranscriptText, &s.CombinedText, &s.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("get slide %d: %w", slideID, err)
	}
	return &s, nil
}

// SearchSlides runs cosine similarity search over pgvector HNSW index for a lecture.
func (db *DB) SearchSlides(ctx context.Context, lectureID uuid.UUID, queryVec []float32, limit int) ([]SlideSearchResult, error) {
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	vecLit := formatVector(queryVec)
	rows, err := db.pool.Query(ctx, `
		SELECT id, lecture_id, slide_index, start_sec, end_sec, image_path, ocr_markdown, transcript_text, combined_text, created_at,
		       1 - (embedding <=> $2::vector) AS similarity
		FROM slides
		WHERE lecture_id = $1 AND embedding IS NOT NULL
		ORDER BY embedding <=> $2::vector
		LIMIT $3
	`, lectureID, vecLit, limit)
	if err != nil {
		return nil, fmt.Errorf("search slides: %w", err)
	}
	defer rows.Close()
	var out []SlideSearchResult
	for rows.Next() {
		var r SlideSearchResult
		if err := rows.Scan(&r.ID, &r.LectureID, &r.SlideIndex, &r.StartSec, &r.EndSec, &r.ImagePath, &r.OCRMarkdown, &r.TranscriptText, &r.CombinedText, &r.CreatedAt, &r.Similarity); err != nil {
			return nil, fmt.Errorf("scan search result: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InsertDrillAttempt stores a Prism-graded recall attempt.
func (db *DB) InsertDrillAttempt(ctx context.Context, a DrillAttempt) (int64, error) {
	probs := a.PrismProbsJSON
	if len(probs) == 0 {
		probs = json.RawMessage("{}")
	}
	var id int64
	err := db.pool.QueryRow(ctx, `
		INSERT INTO drill_attempts (lecture_id, slide_id, question, expected_points, user_transcript, prism_probs_json, verdict)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, a.LectureID, a.SlideID, a.Question, a.ExpectedPoints, a.UserTranscript, probs, a.Verdict).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert drill_attempt: %w", err)
	}
	return id, nil
}

// ListDrillAttempts returns recent drill attempts for a lecture.
func (db *DB) ListDrillAttempts(ctx context.Context, lectureID uuid.UUID, limit int) ([]DrillAttempt, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := db.pool.Query(ctx, `
		SELECT id, lecture_id, slide_id, question, expected_points, user_transcript, prism_probs_json, verdict, created_at
		FROM drill_attempts
		WHERE lecture_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, lectureID, limit)
	if err != nil {
		return nil, fmt.Errorf("list drill_attempts: %w", err)
	}
	defer rows.Close()
	var out []DrillAttempt
	for rows.Next() {
		var a DrillAttempt
		if err := rows.Scan(&a.ID, &a.LectureID, &a.SlideID, &a.Question, &a.ExpectedPoints, &a.UserTranscript, &a.PrismProbsJSON, &a.Verdict, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan drill_attempt: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetCachedExplanation fetches a cached regional explanation for a slide if present.
func (db *DB) GetCachedExplanation(ctx context.Context, slideID int64, lang string) (*CachedExplanation, error) {
	var e CachedExplanation
	err := db.pool.QueryRow(ctx, `
		SELECT id, slide_id, language_code, explanation_text, audio_path, created_at
		FROM explanations_cache
		WHERE slide_id = $1 AND language_code = $2
	`, slideID, lang).Scan(&e.ID, &e.SlideID, &e.LanguageCode, &e.ExplanationText, &e.AudioPath, &e.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// UpsertCachedExplanation saves a generated explanation and its audio path.
func (db *DB) UpsertCachedExplanation(ctx context.Context, slideID int64, lang, text, audioPath string) error {
	_, err := db.pool.Exec(ctx, `
		INSERT INTO explanations_cache (slide_id, language_code, explanation_text, audio_path)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (slide_id, language_code) DO UPDATE SET
			explanation_text = EXCLUDED.explanation_text,
			audio_path       = EXCLUDED.audio_path
	`, slideID, lang, text, audioPath)
	if err != nil {
		return fmt.Errorf("upsert explanation: %w", err)
	}
	return nil
}

func formatVector(v []float32) string {
	var b strings.Builder
	b.Grow(len(v)*10 + 2)
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'f', 6, 32))
	}
	b.WriteByte(']')
	return b.String()
}
