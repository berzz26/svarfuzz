-- 001_init.sql: Initial schema for svarfuzz evaluation telemetry & audio DSP metrics.

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS eval_runs (
    id             UUID PRIMARY KEY,
    name           TEXT NOT NULL,
    suite_list     TEXT NOT NULL,
    model_label    TEXT NOT NULL, -- Always embargo-safe label (e.g. "Preview TTS (Beta)"), never raw ID.
    endpoint_mode  TEXT NOT NULL,
    git_sha        TEXT NOT NULL DEFAULT '',
    config_json    JSONB NOT NULL DEFAULT '{}'::jsonb,
    status         TEXT NOT NULL DEFAULT 'running',
    total_requests INTEGER NOT NULL DEFAULT 0,
    cache_hits     INTEGER NOT NULL DEFAULT 0,
    total_chars    INTEGER NOT NULL DEFAULT 0,
    started_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at    TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS test_cases (
    id            TEXT PRIMARY KEY,
    suite         TEXT NOT NULL,
    category      TEXT NOT NULL DEFAULT '',
    language_code TEXT NOT NULL,
    speaker       TEXT NOT NULL DEFAULT '',
    input_text    TEXT NOT NULL,
    expected_text TEXT NOT NULL DEFAULT '',
    tags_json     JSONB NOT NULL DEFAULT '[]'::jsonb,
    metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS eval_results (
    id                  BIGSERIAL PRIMARY KEY,
    run_id              UUID NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    test_case_id        TEXT NOT NULL REFERENCES test_cases(id),
    take_index          INTEGER NOT NULL DEFAULT 0,
    model_role          TEXT NOT NULL, -- 'preview', 'baseline', or 'stt'
    endpoint            TEXT NOT NULL, -- 'rest' or 'stream'
    request_id          TEXT NOT NULL DEFAULT '',
    http_status         INTEGER NOT NULL DEFAULT 0,
    latency_ms          BIGINT NOT NULL DEFAULT 0,
    ttft_ms             BIGINT NOT NULL DEFAULT 0,
    chunk_count         INTEGER NOT NULL DEFAULT 0,
    chunk_jitter_ms     DOUBLE PRECISION NOT NULL DEFAULT 0,
    audio_duration_ms   BIGINT NOT NULL DEFAULT 0,
    rtf                 DOUBLE PRECISION NOT NULL DEFAULT 0,
    warnings_json       JSONB NOT NULL DEFAULT '[]'::jsonb,
    error_body          TEXT NOT NULL DEFAULT '',
    retry_after_sec     INTEGER NOT NULL DEFAULT 0,
    cache_hit           BOOLEAN NOT NULL DEFAULT FALSE,
    audio_sha256        TEXT NOT NULL DEFAULT '',
    audio_path          TEXT NOT NULL DEFAULT '',
    decoded_ok          BOOLEAN NOT NULL DEFAULT FALSE,
    decoded_codec       TEXT NOT NULL DEFAULT '',
    decoded_sample_rate INTEGER NOT NULL DEFAULT 0,
    transcript_text     TEXT NOT NULL DEFAULT '',
    wer                 DOUBLE PRECISION,
    cer                 DOUBLE PRECISION,
    tag_leak_detected   BOOLEAN NOT NULL DEFAULT FALSE,
    leaked_terms_json   JSONB NOT NULL DEFAULT '[]'::jsonb,
    mean_db             DOUBLE PRECISION,
    max_db              DOUBLE PRECISION,
    clipping_detected   BOOLEAN NOT NULL DEFAULT FALSE,
    extra_metrics_json  JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS audio_windows (
    id           BIGSERIAL PRIMARY KEY,
    result_id    BIGINT NOT NULL REFERENCES eval_results(id) ON DELETE CASCADE,
    window_index INTEGER NOT NULL,
    start_ms     BIGINT NOT NULL,
    end_ms       BIGINT NOT NULL,
    mean_db      DOUBLE PRECISION NOT NULL,
    max_db       DOUBLE PRECISION NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_eval_results_run_id ON eval_results(run_id);
CREATE INDEX IF NOT EXISTS idx_eval_results_test_case_id ON eval_results(test_case_id);
CREATE INDEX IF NOT EXISTS idx_eval_results_tag_leak ON eval_results(tag_leak_detected);
CREATE INDEX IF NOT EXISTS idx_audio_windows_result_window ON audio_windows(result_id, window_index);
