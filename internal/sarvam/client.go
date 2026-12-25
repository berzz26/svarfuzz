package sarvam

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultHTTPTimeout is 120s because preview TTS generation can exceed 60s on long/complex lines.
	DefaultHTTPTimeout = 120 * time.Second
	maxErrorBodyBytes  = 4096
)

// Client wraps plain net/http calls to Sarvam's REST and HTTP-Stream APIs.
// It never logs API keys or raw embargoed model IDs.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NewClient constructs a Sarvam HTTP client with explicit timeouts.
func NewClient(baseURL, apiKey string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// TTSRequest represents the JSON payload for /text-to-speech and /text-to-speech/stream.
type TTSRequest struct {
	Model            string   `json:"model"`
	Text             string   `json:"text"`
	LanguageCode     string   `json:"language_code"`
	Speaker          string   `json:"speaker,omitempty"`
	Pace             *float64 `json:"pace,omitempty"`
	Pitch            *float64 `json:"pitch,omitempty"`
	Loudness         *float64 `json:"loudness,omitempty"`
	SpeechSampleRate *int     `json:"speech_sample_rate,omitempty"`
	OutputAudioCodec string   `json:"output_audio_codec,omitempty"`
	DictID           string   `json:"dict_id,omitempty"`
}

// TTSRESTResult holds decoded audio and telemetry from POST /text-to-speech.
type TTSRESTResult struct {
	HTTPStatus    int
	RequestID     string
	Warnings      []string
	AudioBytes    []byte
	Base64Length  int
	LatencyMS     int64
	RetryAfterSec int
	ErrorBody     string
}

// TTSStreamResult holds raw streamed audio and wire-level timing from POST /text-to-speech/stream.
type TTSStreamResult struct {
	HTTPStatus    int
	RequestID     string
	Warnings      []string
	ContentType   string
	AudioBytes    []byte
	TTFTMS        int64
	LatencyMS     int64
	ChunkCount    int
	ChunkJitterMS float64
	RetryAfterSec int
	ErrorBody     string
}

// STTRequest represents multipart fields for POST /speech-to-text (saaras:v4).
type STTRequest struct {
	Model        string
	Mode         string // transcribe, verbatim, translit, codemix, translate
	LanguageCode string // optional BCP-47 (e.g., en-IN, hi-IN, od-IN)
	Filename     string
	AudioBytes   []byte
}

// STTResult holds transcription and telemetry from POST /speech-to-text.
type STTResult struct {
	HTTPStatus    int
	RequestID     string
	Transcript    string
	LanguageCode  string
	LatencyMS     int64
	RetryAfterSec int
	ErrorBody     string
}

// IsFatalStatus returns true for status codes that must halt the entire run immediately:
// 402 (out of credits), 403 (bad API key), 422 (preview model not enabled on account).
func IsFatalStatus(code int) bool {
	return code == http.StatusPaymentRequired ||
		code == http.StatusForbidden ||
		code == http.StatusUnprocessableEntity
}

// IsRetryableStatus returns true for transient throttling/gateway codes.
func IsRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

// SynthesizeREST calls POST /text-to-speech and decodes audios[0].
func (c *Client) SynthesizeREST(ctx context.Context, reqBody TTSRequest) (*TTSRESTResult, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal tts request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/text-to-speech", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build tts rest request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute tts rest request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("read tts rest body: %w", err)
	}

	res := &TTSRESTResult{
		HTTPStatus:    resp.StatusCode,
		RequestID:     resp.Header.Get("x-request-id"),
		LatencyMS:     elapsedMS,
		RetryAfterSec: parseRetryAfter(resp.Header.Get("Retry-After")),
	}

	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncateString(string(body), maxErrorBodyBytes)
		return res, nil
	}

	var parsed struct {
		RequestID string            `json:"request_id"`
		Audios    []string          `json:"audios"`
		Warnings  []json.RawMessage `json:"warnings"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return res, fmt.Errorf("decode tts rest json: %w", err)
	}
	if parsed.RequestID != "" {
		res.RequestID = parsed.RequestID
	}
	res.Warnings = normalizeWarnings(parsed.Warnings)

	if len(parsed.Audios) == 0 || parsed.Audios[0] == "" {
		return res, errors.New("tts rest response contained empty audios array")
	}
	res.Base64Length = len(parsed.Audios[0])

	audioBytes, err := base64.StdEncoding.DecodeString(parsed.Audios[0])
	if err != nil {
		return res, fmt.Errorf("base64 decode audios[0]: %w", err)
	}
	res.AudioBytes = audioBytes
	return res, nil
}

// SynthesizeStream calls POST /text-to-speech/stream, captures x-tts-warnings immediately
// upon header arrival, and measures TTFT (time to first audio byte) and inter-chunk jitter.
func (c *Client) SynthesizeStream(ctx context.Context, reqBody TTSRequest) (*TTSStreamResult, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal tts stream request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/text-to-speech/stream", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build tts stream request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute tts stream request: %w", err)
	}
	defer resp.Body.Close()

	// Capture headers immediately before draining the stream body.
	res := &TTSStreamResult{
		HTTPStatus:    resp.StatusCode,
		RequestID:     resp.Header.Get("x-request-id"),
		ContentType:   resp.Header.Get("Content-Type"),
		Warnings:      parseWarningsHeader(resp.Header.Get("x-tts-warnings")),
		RetryAfterSec: parseRetryAfter(resp.Header.Get("Retry-After")),
	}

	if resp.StatusCode != http.StatusOK {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		res.LatencyMS = time.Since(start).Milliseconds()
		res.ErrorBody = string(errBytes)
		return res, nil
	}

	var out bytes.Buffer
	buf := make([]byte, 4096)
	var prevChunkAt time.Time
	var deltasMS []float64

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			now := time.Now()
			if res.ChunkCount == 0 {
				res.TTFTMS = now.Sub(start).Milliseconds()
			} else {
				deltasMS = append(deltasMS, float64(now.Sub(prevChunkAt).Microseconds())/1000.0)
			}
			prevChunkAt = now
			res.ChunkCount++
			out.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return res, fmt.Errorf("read tts stream body: %w", readErr)
		}
	}

	res.LatencyMS = time.Since(start).Milliseconds()
	res.AudioBytes = out.Bytes()
	res.ChunkJitterMS = stdDev(deltasMS)
	return res, nil
}

// TranscribeREST calls POST /speech-to-text (saaras:v4) using multipart/form-data.
func (c *Client) TranscribeREST(ctx context.Context, sttReq STTRequest) (*STTResult, error) {
	if len(sttReq.AudioBytes) == 0 {
		return nil, errors.New("stt request audio bytes are empty")
	}

	var bodyBuf bytes.Buffer
	writer := multipart.NewWriter(&bodyBuf)

	safeName := filepath.Base(sttReq.Filename)
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "clip.wav"
	}

	part, err := writer.CreateFormFile("file", safeName)
	if err != nil {
		return nil, fmt.Errorf("create multipart file field: %w", err)
	}
	if _, err := part.Write(sttReq.AudioBytes); err != nil {
		return nil, fmt.Errorf("write multipart audio bytes: %w", err)
	}
	if sttReq.Model != "" {
		_ = writer.WriteField("model", sttReq.Model)
	}
	if sttReq.Mode != "" {
		_ = writer.WriteField("mode", sttReq.Mode)
	}
	if sttReq.LanguageCode != "" {
		_ = writer.WriteField("language_code", sttReq.LanguageCode)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/speech-to-text", &bodyBuf)
	if err != nil {
		return nil, fmt.Errorf("build stt request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute stt request: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	elapsedMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("read stt response body: %w", err)
	}

	res := &STTResult{
		HTTPStatus:    resp.StatusCode,
		RequestID:     resp.Header.Get("x-request-id"),
		LatencyMS:     elapsedMS,
		RetryAfterSec: parseRetryAfter(resp.Header.Get("Retry-After")),
	}

	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncateString(string(respBytes), maxErrorBodyBytes)
		return res, nil
	}

	var parsed struct {
		RequestID    string `json:"request_id"`
		Transcript   string `json:"transcript"`
		LanguageCode string `json:"language_code"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return res, fmt.Errorf("decode stt json: %w", err)
	}
	if parsed.RequestID != "" {
		res.RequestID = parsed.RequestID
	}
	res.Transcript = parsed.Transcript
	res.LanguageCode = parsed.LanguageCode
	return res, nil
}

func parseWarningsHeader(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &items); err == nil {
		return normalizeWarnings(items)
	}
	return []string{raw}
}

func normalizeWarnings(items []json.RawMessage) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			out = append(out, s)
		} else {
			out = append(out, strings.TrimSpace(string(raw)))
		}
	}
	return out
}

func parseRetryAfter(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return secs
	}
	return 0
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "...(truncated)"
}

func stdDev(vals []float64) float64 {
	if len(vals) < 2 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(len(vals))
	var sqDiff float64
	for _, v := range vals {
		d := v - mean
		sqDiff += d * d
	}
	return math.Sqrt(sqDiff / float64(len(vals)))
}
