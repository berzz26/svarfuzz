package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	keyPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	allowedExts = map[string]bool{
		"wav":      true,
		"mp3":      true,
		"aac":      true,
		"flac":     true,
		"opus":     true,
		"pcm":      true,
		"linear16": true,
		"mulaw":    true,
		"alaw":     true,
		"bin":      true,
	}
)

// TTSCacheKey defines the canonical request fields hashed for TTS disk caching.
// ModelRole must be a safe role ("preview" or "baseline"), never a raw embargoed model ID.
type TTSCacheKey struct {
	ModelRole    string   `json:"model_role"`
	Endpoint     string   `json:"endpoint"`
	Text         string   `json:"text"`
	LanguageCode string   `json:"language_code"`
	Speaker      string   `json:"speaker"`
	Pace         *float64 `json:"pace,omitempty"`
	Pitch        *float64 `json:"pitch,omitempty"`
	Loudness     *float64 `json:"loudness,omitempty"`
	SampleRate   *int     `json:"sample_rate,omitempty"`
	Codec        string   `json:"codec"`
	DictID       string   `json:"dict_id,omitempty"`
	TakeIndex    int      `json:"take_index"`
}

// TTSCacheEntry stores metadata alongside cached TTS audio bytes.
type TTSCacheEntry struct {
	RequestID     string    `json:"request_id"`
	HTTPStatus    int       `json:"http_status"`
	LatencyMS     int64     `json:"latency_ms"`
	TTFTMS        int64     `json:"ttft_ms"`
	ChunkCount    int       `json:"chunk_count"`
	ChunkJitterMS float64   `json:"chunk_jitter_ms"`
	Warnings      []string  `json:"warnings,omitempty"`
	ErrorBody     string    `json:"error_body,omitempty"`
	RetryAfterSec int       `json:"retry_after_sec,omitempty"`
	Codec         string    `json:"codec"`
	AudioExt      string    `json:"audio_ext"`
	AudioSHA256   string    `json:"audio_sha256,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// STTCacheEntry stores metadata and transcript text for cached saaras:v4 STT responses.
type STTCacheEntry struct {
	RequestID    string    `json:"request_id"`
	HTTPStatus   int       `json:"http_status"`
	LatencyMS    int64     `json:"latency_ms"`
	Transcript   string    `json:"transcript"`
	LanguageCode string    `json:"language_code"`
	ErrorBody    string    `json:"error_body,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ComputeTTSKey returns the lowercase hex SHA-256 hash of a canonical TTSCacheKey.
func ComputeTTSKey(k TTSCacheKey) (string, error) {
	b, err := json.Marshal(k)
	if err != nil {
		return "", fmt.Errorf("marshal tts cache key: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ComputeSTTKey returns the lowercase hex SHA-256 hash of an STT request identity.
func ComputeSTTKey(audioSHA, sttModel, mode, lang string) string {
	payload := struct {
		AudioSHA string `json:"audio_sha"`
		STTModel string `json:"stt_model"`
		Mode     string `json:"mode"`
		Lang     string `json:"lang"`
	}{
		AudioSHA: audioSHA,
		STTModel: sttModel,
		Mode:     mode,
		Lang:     lang,
	}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// HashBytes returns the lowercase hex SHA-256 hash of raw bytes.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Store manages SHA-256 keyed TTS audio clips and STT transcripts on local disk.
type Store struct {
	absBaseDir string
}

// NewStore initializes a cache store rooted at baseDir.
func NewStore(baseDir string) (*Store, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, errors.New("cache base directory must not be empty")
	}
	abs, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve cache dir: %w", err)
	}
	for _, sub := range []string{"tts", "stt"} {
		if err := os.MkdirAll(filepath.Join(abs, sub), 0o750); err != nil {
			return nil, fmt.Errorf("create cache subdir %s: %w", sub, err)
		}
	}
	return &Store{absBaseDir: abs}, nil
}

// GetTTS retrieves a cached TTS entry and audio bytes if present.
func (s *Store) GetTTS(key string) (*TTSCacheEntry, []byte, string, bool, error) {
	metaPath, err := s.safePath("tts", key, ".meta.json")
	if err != nil {
		return nil, nil, "", false, err
	}
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, "", false, nil
		}
		return nil, nil, "", false, fmt.Errorf("read tts cache meta: %w", err)
	}

	var entry TTSCacheEntry
	if err := json.Unmarshal(metaBytes, &entry); err != nil {
		return nil, nil, "", false, fmt.Errorf("decode tts cache meta: %w", err)
	}

	if entry.AudioExt == "" {
		return &entry, nil, "", true, nil
	}

	audioPath, err := s.safePath("tts", key, "."+strings.ToLower(strings.TrimPrefix(entry.AudioExt, ".")))
	if err != nil {
		return nil, nil, "", false, err
	}
	audioBytes, err := os.ReadFile(audioPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Metadata exists but audio file is missing; treat as cache miss.
			return nil, nil, "", false, nil
		}
		return nil, nil, "", false, fmt.Errorf("read tts cache audio: %w", err)
	}
	return &entry, audioBytes, audioPath, true, nil
}

// PutTTS writes cached TTS audio (if non-empty) and metadata atomically.
func (s *Store) PutTTS(key, ext string, entry TTSCacheEntry, audio []byte) (string, error) {
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}

	var audioPath string
	if len(audio) > 0 {
		cleanExt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if !allowedExts[cleanExt] {
			return "", fmt.Errorf("unsupported cache audio extension %q", ext)
		}
		var err error
		audioPath, err = s.safePath("tts", key, "."+cleanExt)
		if err != nil {
			return "", err
		}
		if err := atomicWriteFile(audioPath, audio, 0o640); err != nil {
			return "", fmt.Errorf("write tts cache audio: %w", err)
		}
		entry.AudioExt = cleanExt
		if entry.AudioSHA256 == "" {
			entry.AudioSHA256 = HashBytes(audio)
		}
	}

	metaPath, err := s.safePath("tts", key, ".meta.json")
	if err != nil {
		return "", err
	}
	metaBytes, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal tts cache meta: %w", err)
	}
	if err := atomicWriteFile(metaPath, metaBytes, 0o640); err != nil {
		return "", fmt.Errorf("write tts cache meta: %w", err)
	}
	return audioPath, nil
}

// GetSTT retrieves a cached STT entry if present.
func (s *Store) GetSTT(key string) (*STTCacheEntry, bool, error) {
	p, err := s.safePath("stt", key, ".json")
	if err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read stt cache: %w", err)
	}
	var entry STTCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false, fmt.Errorf("decode stt cache: %w", err)
	}
	return &entry, true, nil
}

// PutSTT writes a cached STT entry atomically.
func (s *Store) PutSTT(key string, entry STTCacheEntry) error {
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	p, err := s.safePath("stt", key, ".json")
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal stt cache: %w", err)
	}
	if err := atomicWriteFile(p, data, 0o640); err != nil {
		return fmt.Errorf("write stt cache: %w", err)
	}
	return nil
}

func (s *Store) safePath(subdir, key, suffix string) (string, error) {
	if subdir != "tts" && subdir != "stt" {
		return "", fmt.Errorf("invalid cache subdir %q", subdir)
	}
	if !keyPattern.MatchString(key) {
		return "", fmt.Errorf("invalid cache key %q (must be 64 lowercase hex chars)", key)
	}
	if suffix != ".meta.json" && suffix != ".json" {
		ext := strings.TrimPrefix(suffix, ".")
		if !allowedExts[ext] {
			return "", fmt.Errorf("invalid cache suffix %q", suffix)
		}
	}

	target := filepath.Join(s.absBaseDir, subdir, key+suffix)
	resolved, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve cache path: %w", err)
	}
	prefix := s.absBaseDir + string(filepath.Separator)
	if !strings.HasPrefix(resolved, prefix) {
		return "", fmt.Errorf("cache path escapes base directory")
	}
	return resolved, nil
}

func atomicWriteFile(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".svarfuzz-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
