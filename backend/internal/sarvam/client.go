package sarvam

import (
	"archive/zip"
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
	"regexp"
	"sort"
	"strconv"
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
// For type "choice", Criteria maps option_id -> condition description.
type PrismQuestion struct {
	Type         string            `json:"type"` // "noul", "choice", or "score"
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
	Levels       int               `json:"levels,omitempty"`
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
		maxTokens = 1024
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
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && len(parsed.Choices) > 0 {
		msg := parsed.Choices[0].Message
		if strings.TrimSpace(msg.Content) != "" {
			res.Content = strings.TrimSpace(msg.Content)
		} else {
			res.Content = strings.TrimSpace(msg.ReasoningContent)
		}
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

// GetDocAIDownloadURL fetches the presigned ZIP download URL for a completed parse job.
func (c *Client) GetDocAIDownloadURL(ctx context.Context, jobID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/doc-ai/v1/job/"+jobID+"/download-url", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("api-subscription-key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download-url HTTP %d: %s", resp.StatusCode, truncate(string(body), 512))
	}

	var parsed struct {
		DownloadURL string `json:"download_url"`
		URL         string `json:"url"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode download-url json: %w", err)
	}
	if parsed.DownloadURL != "" {
		return parsed.DownloadURL, nil
	}
	if parsed.URL != "" {
		return parsed.URL, nil
	}
	return "", fmt.Errorf("download-url response missing URL: %s", truncate(string(body), 512))
}

// ParsePDFAndExtractPages submits a multi-page PDF to Sarvam Vision Doc AI, polls until
// completion, downloads the result ZIP, and returns extracted Markdown per page.
func (c *Client) ParsePDFAndExtractPages(ctx context.Context, pdfBytes []byte, filename, lang string) ([]string, string, error) {
	job, err := c.SubmitDocAI(ctx, pdfBytes, filename, lang, "md")
	if err != nil {
		return nil, "", fmt.Errorf("submit doc-ai: %w", err)
	}
	if job.HTTPStatus != http.StatusOK && job.HTTPStatus != http.StatusCreated && job.HTTPStatus != http.StatusAccepted {
		return nil, job.JobID, fmt.Errorf("doc-ai submit HTTP %d: %s", job.HTTPStatus, job.RawBody)
	}
	if job.JobID == "" {
		return nil, "", fmt.Errorf("doc-ai submit missing job_id: %s", job.RawBody)
	}

	pollDeadline := time.Now().Add(120 * time.Second)
	status := job.Status
	for {
		if status == "completed" || status == "partially_completed" {
			break
		}
		if status == "failed" || status == "rejected" {
			return nil, job.JobID, fmt.Errorf("doc-ai job %s ended with status %s", job.JobID, status)
		}
		if time.Now().After(pollDeadline) {
			return nil, job.JobID, fmt.Errorf("doc-ai job %s timed out (last status=%s)", job.JobID, status)
		}
		select {
		case <-ctx.Done():
			return nil, job.JobID, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		st, err := c.GetDocAIStatus(ctx, job.JobID)
		if err != nil {
			return nil, job.JobID, fmt.Errorf("poll doc-ai status: %w", err)
		}
		status = st.Status
	}

	dlURL, err := c.GetDocAIDownloadURL(ctx, job.JobID)
	if err != nil {
		return nil, job.JobID, err
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, job.JobID, err
	}
	dlResp, err := c.httpClient.Do(dlReq)
	if err != nil {
		return nil, job.JobID, fmt.Errorf("download doc-ai zip: %w", err)
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return nil, job.JobID, fmt.Errorf("download doc-ai zip HTTP %d", dlResp.StatusCode)
	}
	zipBytes, err := io.ReadAll(dlResp.Body)
	if err != nil {
		return nil, job.JobID, fmt.Errorf("read doc-ai zip: %w", err)
	}

	pages, err := extractMarkdownPagesFromZIP(zipBytes)
	if err != nil {
		return nil, job.JobID, err
	}
	return pages, job.JobID, nil
}

var pageNumRe = regexp.MustCompile(`(\d+)`)

func extractMarkdownPagesFromZIP(zipBytes []byte) ([]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("open doc-ai zip: %w", err)
	}

	type mdFile struct {
		name    string
		pageNum int
		content string
	}
	var perPage []mdFile
	var combined string

	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(f.Name), ".md") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(b))
		base := strings.ToLower(filepath.Base(f.Name))
		if strings.Contains(base, "page") {
			num := 0
			if m := pageNumRe.FindStringSubmatch(base); len(m) == 2 {
				num, _ = strconv.Atoi(m[1])
			}
			perPage = append(perPage, mdFile{name: f.Name, pageNum: num, content: text})
		} else if len(text) > len(combined) {
			combined = text
		}
	}

	if len(perPage) > 0 {
		sort.Slice(perPage, func(i, j int) bool {
			if perPage[i].pageNum != perPage[j].pageNum {
				return perPage[i].pageNum < perPage[j].pageNum
			}
			return perPage[i].name < perPage[j].name
		})
		out := make([]string, len(perPage))
		for i, p := range perPage {
			out[i] = p.content
		}
		return out, nil
	}

	if combined == "" {
		return nil, nil
	}
	// Split combined markdown on explicit page markers or horizontal rules if present.
	parts := regexp.MustCompile(`(?m)^(?:<!--\s*page[^>]*-->|-{3,})\s*$`).Split(combined, -1)
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return []string{combined}, nil
	}
	return out, nil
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
