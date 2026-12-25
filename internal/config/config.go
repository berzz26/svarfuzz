package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

const (
	// PreviewModelLabel is the public-safe display name for the unreleased preview TTS model.
	// Never log, store, or print the raw SARVAM_TTS_PREVIEW_MODEL value.
	PreviewModelLabel  = "Preview TTS (Beta)"
	DefaultBaselineTTS = "bulbul:v4-flash"
	DefaultSTTModel    = "saaras:v4"
	DefaultBaseURL     = "https://api.sarvam.ai"
	DefaultCacheDir    = "./cache"
	DefaultDatabaseURL = "postgres://svarfuzz:svarfuzz@127.0.0.1:5435/svarfuzz?sslmode=disable"
)

// Config holds runtime configuration loaded from environment variables (and optional .env).
type Config struct {
	APIKey          string
	PreviewTTSModel string // Embargoed ID — only sent in API request bodies, never logged.
	BaselineTTS     string
	STTModel        string
	DictID          string
	BaseURL         string
	DatabaseURL     string
	CacheDir        string
}

// Load reads .env (if present) and validates required environment variables.
func Load() (*Config, error) {
	// Ignore missing .env so env vars can also be injected directly by the shell.
	_ = godotenv.Load()

	cfg := &Config{
		APIKey:          strings.TrimSpace(os.Getenv("SARVAM_API_KEY")),
		PreviewTTSModel: strings.TrimSpace(os.Getenv("SARVAM_TTS_PREVIEW_MODEL")),
		BaselineTTS:     envOrDefault("SARVAM_TTS_BASELINE_MODEL", DefaultBaselineTTS),
		STTModel:        envOrDefault("SARVAM_STT_MODEL", DefaultSTTModel),
		DictID:          strings.TrimSpace(os.Getenv("SARVAM_DICT_ID")),
		BaseURL:         strings.TrimRight(envOrDefault("SARVAM_BASE_URL", DefaultBaseURL), "/"),
		DatabaseURL:     strings.TrimSpace(os.Getenv("DATABASE_URL")),
		CacheDir:        envOrDefault("SVARFUZZ_CACHE_DIR", DefaultCacheDir),
	}

	if cfg.APIKey == "" || cfg.APIKey == "your_sarvam_api_key_here" {
		return nil, errors.New("SARVAM_API_KEY is not set (add it to untracked .env)")
	}
	if cfg.PreviewTTSModel == "" || cfg.PreviewTTSModel == "your_preview_tts_model_id_here" {
		return nil, errors.New("SARVAM_TTS_PREVIEW_MODEL is not set (add it to untracked .env)")
	}
	if !strings.HasPrefix(cfg.BaseURL, "https://") {
		return nil, fmt.Errorf("SARVAM_BASE_URL must use https://")
	}

	return cfg, nil
}

// DisplayModel returns a public-safe label for any model ID so embargoed IDs never leak.
func (c *Config) DisplayModel(rawModel string) string {
	if rawModel == c.PreviewTTSModel {
		return PreviewModelLabel
	}
	return rawModel
}

// LoadDatabaseURL returns DATABASE_URL from .env/environment or the local default
// without requiring SARVAM_API_KEY (used by DB-only commands like migrate and list-runs).
func LoadDatabaseURL() string {
	_ = godotenv.Load()
	return envOrDefault("DATABASE_URL", DefaultDatabaseURL)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
