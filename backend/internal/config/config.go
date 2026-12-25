package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

const (
	DefaultBaseURL     = "https://api.sarvam.ai"
	DefaultDatabaseURL = "postgres://svarfuzz:svarfuzz@127.0.0.1:5436/svarfuzz?sslmode=disable"
	DefaultDataDir     = "./data"
	DefaultAPIAddr     = "127.0.0.1:8090"
)

// Config holds runtime configuration for the Slide-Aware Lecture Drill Engine backend.
type Config struct {
	APIKey      string // Never logged or returned in API responses.
	BaseURL     string
	DatabaseURL string
	DataDir     string
	APIAddr     string
}

// Load reads .env (from cwd or parent dir) and validates required values.
func Load() (*Config, error) {
	// Support running from either repo root or backend/.
	_ = godotenv.Load(".env")
	_ = godotenv.Load("../.env")

	cfg := &Config{
		APIKey:      strings.TrimSpace(os.Getenv("SARVAM_API_KEY")),
		BaseURL:     strings.TrimRight(envOrDefault("SARVAM_BASE_URL", DefaultBaseURL), "/"),
		DatabaseURL: envOrDefault("DATABASE_URL", DefaultDatabaseURL),
		DataDir:     envOrDefault("SVARFUZZ_DATA_DIR", DefaultDataDir),
		APIAddr:     envOrDefault("SVARFUZZ_API_ADDR", DefaultAPIAddr),
	}

	if cfg.APIKey == "" || cfg.APIKey == "your_sarvam_api_key_here" {
		return nil, errors.New("SARVAM_API_KEY is not set (add it to untracked .env)")
	}
	if !strings.HasPrefix(cfg.BaseURL, "https://") {
		return nil, fmt.Errorf("SARVAM_BASE_URL must use https://")
	}
	return cfg, nil
}

// LoadDatabaseURL returns DATABASE_URL without requiring SARVAM_API_KEY.
func LoadDatabaseURL() string {
	_ = godotenv.Load(".env")
	_ = godotenv.Load("../.env")
	return envOrDefault("DATABASE_URL", DefaultDatabaseURL)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
