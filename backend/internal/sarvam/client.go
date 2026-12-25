package sarvam

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultHTTPTimeout = 120 * time.Second

	ModelEmbeddings = "embeddinggemma-2"
	ModelPrism      = "sarvam-prism"
	ModelChat105B   = "sarvam-105b"
	ModelTTSFlash   = "bulbul:v4-flash"
	ModelSTTSaaras  = "saaras:v4"

	maxErrBytes = 4096
)

// Client provides plain net/http wrappers for all 6 Sarvam products used by svarfuzz.
// API keys are never logged.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NewClient creates a Sarvam API client with explicit timeout.
func NewClient(baseURL, apiKey string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: timeout},
	}
}

// --- 1. Embeddings (POST /v2/embeddings) ---

// Embed calls POST /v2/embeddings using embeddinggemma-2 (768-dim unit vectors).
func (c *Client) Embed(ctx context.Context, texts []string) (vectors [][]float32, rawErr string, httpStatus int, latencyMS int64, err error) {
	if len(texts) == 0 {
		return nil, "", 0, 0, errors.New("texts must not be empty")
	}
	payload, err := json.Marshal(map[string]any{
		"model": ModelEmbeddings,
		"input": texts,
	})
	if err != nil {
		return nil, "", 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v2/embeddings", bytes.NewReader(payload))
	if err != nil {
		return nil, "", 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", 0, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS = time.Since(start).Milliseconds()
	if err != nil {
		return nil, "", resp.StatusCode, latencyMS, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, truncate(string(body), maxErrBytes), resp.StatusCode, latencyMS, nil
	}

	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, truncate(string(body), maxErrBytes), resp.StatusCode, latencyMS, fmt.Errorf("decode embeddings json: %w", err)
	}
	vectors = make([][]float32, len(parsed.Data))
	for _, item := range parsed.Data {
		if item.Index >= 0 && item.Index < len(vectors) {
			vectors[item.Index] = item.Embedding
		}
	}
	return vectors, "", resp.StatusCode, latencyMS, nil
}

// --- 2. Sarvam Prism Decisions API (POST /v2/systemone) ---

// PrismQuestion defines a typed System-1 decision question for sarvam-prism.
type PrismQuestion struct {
	Type         string   `json:"type"` // "noul", "choice", or "score"
	Instructions string   `json:"instructions"`
	Options      []string `json:"options,omitempty"`
	Levels       int      `json:"levels,omitempty"`
}

// PrismResult holds the raw response and timing from POST /v2/systemone.
type PrismResult struct {
	HTTPStatus int
	LatencyMS  int64
	RawJSON    json.RawMessage
	ErrorBody  string
}

// ScorePrism calls POST /v2/systemone using sarvam-prism for calibrated probabilities.
func (c *Client) ScorePrism(ctx context.Context, state any, questions map[string]PrismQuestion) (*PrismResult, error) {
	payload, err := json.Marshal(map[string]any{
		"model":     ModelPrism,
		"state":     state,
		"questions": questions,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v2/systemone", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}
	res := &PrismResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
	}
	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncate(string(body), maxErrBytes)
		return res, nil
	}
	res.RawJSON = json.RawMessage(body)
	return res, nil
}

// --- 3. Sarvam 105B Chat Completions (POST /v2/chat/completions) ---

// ChatMessage represents a single role/content turn for sarvam-105b.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatResult holds the assistant text and timing from POST /v2/chat/completions.
type ChatResult struct {
	HTTPStatus int
	LatencyMS  int64
	Content    string
	RawJSON    json.RawMessage
	ErrorBody  string
}

// ChatComplete calls POST /v2/chat/completions with sarvam-105b.
func (c *Client) ChatComplete(ctx context.Context, messages []ChatMessage, maxTokens int) (*ChatResult, error) {
	if maxTokens <= 0 {
		maxTokens = 512
	}
	payload, err := json.Marshal(map[string]any{
		"model":      ModelChat105B,
		"messages":   messages,
		"max_tokens": maxTokens,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v2/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}
	res := &ChatResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
	}
	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncate(string(body), maxErrBytes)
		return res, nil
	}
	res.RawJSON = json.RawMessage(body)

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && len(parsed.Choices) > 0 {
		res.Content = parsed.Choices[0].Message.Content
	}
	return res, nil
}

// --- 4. Sarvam Vision / Document AI (POST /doc-ai/v1/job/parse) ---

// DocAIJobResult holds the submission or status response for Document AI jobs.
type DocAIJobResult struct {
	HTTPStatus int
	LatencyMS  int64
	JobID      string
	Status     string
	RawBody    string
}

// SubmitDocAI uploads a PDF/image to POST /doc-ai/v1/job/parse.
func (c *Client) SubmitDocAI(ctx context.Context, fileBytes []byte, filename, lang, outputFormat string) (*DocAIJobResult, error) {
	if len(fileBytes) == 0 {
		return nil, errors.New("doc-ai fileBytes must not be empty")
	}
	if lang == "" {
		lang = "en-IN"
	}
	if outputFormat == "" {
		outputFormat = "md"
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	safeName := filepath.Base(filename)
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "slides.pdf"
	}
	part, err := mw.CreateFormFile("file", safeName)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(fileBytes); err != nil {
		return nil, err
	}
	_ = mw.WriteField("language", lang)
	_ = mw.WriteField("output_format", outputFormat)
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/doc-ai/v1/job/parse", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}

	res := &DocAIJobResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
		RawBody:    truncate(string(body), maxErrBytes),
	}
	var parsed struct {
		JobID  string `json:"job_id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		res.JobID = parsed.JobID
		res.Status = parsed.Status
	}
	return res, nil
}

// GetDocAIStatus polls GET /doc-ai/v1/job/{jobID}/status.
func (c *Client) GetDocAIStatus(ctx context.Context, jobID string) (*DocAIJobResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/doc-ai/v1/job/"+jobID+"/status", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}

	res := &DocAIJobResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
		JobID:      jobID,
		RawBody:    truncate(string(body), maxErrBytes),
	}
	var parsed struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		res.Status = parsed.Status
	}
	return res, nil
}

// --- 5. Bulbul v4 Flash TTS (POST /text-to-speech) ---

// TTSResult holds decoded WAV audio and telemetry from Bulbul v4 Flash.
type TTSResult struct {
	HTTPStatus int
	LatencyMS  int64
	RequestID  string
	AudioBytes []byte
	ErrorBody  string
}

// SynthesizeTTS calls POST /text-to-speech using bulbul:v4-flash.
func (c *Client) SynthesizeTTS(ctx context.Context, text, lang, speaker string) (*TTSResult, error) {
	if lang == "" {
		lang = "hi-IN"
	}
	if speaker == "" {
		speaker = "ishita_enhi_customer_expressive"
	}
	payload, err := json.Marshal(map[string]any{
		"model":              ModelTTSFlash,
		"text":               text,
		"language_code":      lang,
		"speaker":            speaker,
		"output_audio_codec": "wav",
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/text-to-speech", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}

	res := &TTSResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
		RequestID:  resp.Header.Get("x-request-id"),
	}
	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncate(string(body), maxErrBytes)
		return res, nil
	}

	var parsed struct {
		RequestID string   `json:"request_id"`
		Audios    []string `json:"audios"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return res, fmt.Errorf("decode tts json: %w", err)
	}
	if parsed.RequestID != "" {
		res.RequestID = parsed.RequestID
	}
	if len(parsed.Audios) == 0 || parsed.Audios[0] == "" {
		return res, errors.New("tts response missing audio")
	}
	audio, err := base64.StdEncoding.DecodeString(parsed.Audios[0])
	if err != nil {
		return res, fmt.Errorf("decode tts base64: %w", err)
	}
	res.AudioBytes = audio
	return res, nil
}

// --- 6. Saaras v4 STT (POST /speech-to-text) ---

// STTResult holds transcription and telemetry from Saaras v4.
type STTResult struct {
	HTTPStatus   int
	LatencyMS    int64
	RequestID    string
	Transcript   string
	LanguageCode string
	ErrorBody    string
}

// TranscribeSTT calls POST /speech-to-text using saaras:v4.
func (c *Client) TranscribeSTT(ctx context.Context, audioBytes []byte, filename, mode, lang string) (*STTResult, error) {
	if len(audioBytes) == 0 {
		return nil, errors.New("audioBytes must not be empty")
	}
	if mode == "" {
		mode = "transcribe"
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	safeName := filepath.Base(filename)
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "clip.wav"
	}
	part, err := mw.CreateFormFile("file", safeName)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(audioBytes); err != nil {
		return nil, err
	}
	_ = mw.WriteField("model", ModelSTTSaaras)
	_ = mw.WriteField("mode", mode)
	if lang != "" {
		_ = mw.WriteField("language_code", lang)
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/speech-to-text", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("api-subscription-key", c.apiKey)

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}

	res := &STTResult{
		HTTPStatus: resp.StatusCode,
		LatencyMS:  latencyMS,
		RequestID:  resp.Header.Get("x-request-id"),
	}
	if resp.StatusCode != http.StatusOK {
		res.ErrorBody = truncate(string(body), maxErrBytes)
		return res, nil
	}
	var parsed struct {
		RequestID    string `json:"request_id"`
		Transcript   string `json:"transcript"`
		LanguageCode string `json:"language_code"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return res, fmt.Errorf("decode stt json: %w", err)
	}
	if parsed.RequestID != "" {
		res.RequestID = parsed.RequestID
	}
	res.Transcript = parsed.Transcript
	res.LanguageCode = parsed.LanguageCode
	return res, nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}
