-- 001_init.sql: Slide-Aware Technical Lecture Drill Engine schema with pgvector HNSW.

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS lectures (
    id           UUID PRIMARY KEY,
    title        TEXT NOT NULL,
    source_type  TEXT NOT NULL, -- 'youtube' or 'upload'
    source_url   TEXT NOT NULL DEFAULT '',
    video_path   TEXT NOT NULL DEFAULT '',
    language     TEXT NOT NULL DEFAULT 'en-IN',
    duration_sec DOUBLE PRECISION NOT NULL DEFAULT 0,
    slide_count  INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT 'queued', -- 'queued', 'ingesting', 'ready', 'failed'
    error_msg    TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS slides (
    id              BIGSERIAL PRIMARY KEY,
    lecture_id      UUID NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
    slide_index     INTEGER NOT NULL,
    start_sec       DOUBLE PRECISION NOT NULL,
    end_sec         DOUBLE PRECISION NOT NULL,
    image_path      TEXT NOT NULL,
    ocr_markdown    TEXT NOT NULL DEFAULT '',
    transcript_text TEXT NOT NULL DEFAULT '',
    combined_text   TEXT NOT NULL DEFAULT '',
    embedding       vector(768),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (lecture_id, slide_index)
);

CREATE INDEX IF NOT EXISTS idx_slides_lecture ON slides(lecture_id, slide_index);
CREATE INDEX IF NOT EXISTS idx_slides_embedding_hnsw ON slides USING hnsw (embedding vector_cosine_ops);

CREATE TABLE IF NOT EXISTS drill_attempts (
    id              BIGSERIAL PRIMARY KEY,
    lecture_id      UUID NOT NULL REFERENCES lectures(id) ON DELETE CASCADE,
    slide_id        BIGINT NOT NULL REFERENCES slides(id) ON DELETE CASCADE,
    question        TEXT NOT NULL,
    expected_points TEXT NOT NULL DEFAULT '',
    user_transcript TEXT NOT NULL DEFAULT '',
    prism_probs_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    verdict         TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_drill_attempts_lecture ON drill_attempts(lecture_id, created_at DESC);

CREATE TABLE IF NOT EXISTS explanations_cache (
    id               BIGSERIAL PRIMARY KEY,
    slide_id         BIGINT NOT NULL REFERENCES slides(id) ON DELETE CASCADE,
    language_code    TEXT NOT NULL,
    explanation_text TEXT NOT NULL,
    audio_path       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (slide_id, language_code)
);
