package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
	"github.com/google/uuid"
)

func (s *Server) handleDrillQuestion(w http.ResponseWriter, r *http.Request) {
	lectureID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	var body struct {
		SlideID  int64  `json:"slide_id"`
		Language string `json:"language"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&body); err != nil && err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	lang := strings.TrimSpace(body.Language)
	if lang == "" {
		lang = "hi-IN"
	}
	if _, ok := allowedTutorLangs[lang]; !ok {
		writeError(w, http.StatusBadRequest, "unsupported language code")
		return
	}

	slides, err := s.db.ListSlidesByLecture(r.Context(), lectureID)
	if err != nil || len(slides) == 0 {
		writeError(w, http.StatusNotFound, "no slides found for lecture")
		return
	}

	var target *storage.Slide
	if body.SlideID > 0 {
		for i := range slides {
			if slides[i].ID == body.SlideID {
				target = &slides[i]
				break
			}
		}
	}
	if target == nil {
		// Pick slide with richest combined text by default.
		best := &slides[0]
		for i := 1; i < len(slides); i++ {
			if len(slides[i].CombinedText) > len(best.CombinedText) {
				best = &slides[i]
			}
		}
		target = best
	}

	prompt := fmt.Sprintf(
		"Based on this technical lecture slide, generate ONE short active-recall question for a student and 2-3 concise expected key points. Respond STRICTLY with JSON: {\"question\":\"...\",\"expected_points\":\"...\"}. Keep the question conversational, under 200 characters, in %s.\n\nSlide OCR:\n%s\n\nTranscript:\n%s",
		allowedTutorLangs[lang], target.OCRMarkdown, target.TranscriptText,
	)

	chatRes, err := s.client.ChatComplete(r.Context(), []sarvam.ChatMessage{
		{Role: "system", Content: "You are a strict CS tutor returning valid JSON only."},
		{Role: "user", Content: prompt},
	}, 1024)
	if err != nil || chatRes.HTTPStatus != http.StatusOK {
		writeError(w, http.StatusBadGateway, "failed to generate drill question")
		return
	}

	question, expectedPoints := parseDrillJSON(chatRes.Content, target)
	qAudioURL := ""
	ttsRes, ttsErr := s.client.SynthesizeTTS(r.Context(), truncateRunes(question, 400), lang, speakerForLang(lang))
	if ttsErr == nil && ttsRes.HTTPStatus == http.StatusOK && len(ttsRes.AudioBytes) > 0 {
		filename := fmt.Sprintf("drill_q_%s.wav", uuid.New().String())
		dst := filepath.Join(s.absDataDir, "audio", filename)
		if err := os.WriteFile(dst, ttsRes.AudioBytes, 0o640); err == nil {
			qAudioURL = "/media/audio/" + filename
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"slide_id":           target.ID,
		"slide_index":        target.SlideIndex,
		"start_sec":          target.StartSec,
		"end_sec":            target.EndSec,
		"image_url":          fmt.Sprintf("/media/slides/%d", target.ID),
		"question":           question,
		"expected_points":    expectedPoints,
		"question_audio_url": qAudioURL,
	})
}

func (s *Server) handleDrillEvaluate(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	var (
		slideID        int64
		question       string
		expectedPoints string
		userTranscript string
		lang           string
	)

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadAudioBytes)
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "invalid or oversized audio upload")
			return
		}
		var err error
		slideID, err = strconv.ParseInt(r.FormValue("slide_id"), 10, 64)
		if err != nil || slideID <= 0 {
			writeError(w, http.StatusBadRequest, "invalid slide_id")
			return
		}
		question = strings.TrimSpace(r.FormValue("question"))
		expectedPoints = strings.TrimSpace(r.FormValue("expected_points"))
		lang = strings.TrimSpace(r.FormValue("language"))
		if lang == "" {
			lang = "hi-IN"
		}

		audioFile, header, err := r.FormFile("audio")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing audio file field 'audio'")
			return
		}
		defer audioFile.Close()

		rawBytes, err := io.ReadAll(io.LimitReader(audioFile, maxUploadAudioBytes))
		if err != nil || len(rawBytes) == 0 {
			writeError(w, http.StatusBadRequest, "empty audio upload")
			return
		}

		wavBytes, convErr := convertTo16kWAV(r.Context(), rawBytes, filepath.Ext(filepath.Base(header.Filename)))
		if convErr != nil {
			// Fallback to raw bytes if ffmpeg conversion wasn't needed/failed.
			wavBytes = rawBytes
		}

		sttRes, sttErr := s.client.TranscribeSTT(r.Context(), wavBytes, "answer.wav", "codemix", lang)
		if sttErr != nil || sttRes.HTTPStatus != http.StatusOK {
			writeError(w, http.StatusBadGateway, "saaras STT transcription failed")
			return
		}
		userTranscript = strings.TrimSpace(sttRes.Transcript)
	} else {
		var body struct {
			SlideID        int64  `json:"slide_id"`
			Question       string `json:"question"`
			ExpectedPoints string `json:"expected_points"`
			AnswerText     string `json:"answer_text"`
			Language       string `json:"language"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		slideID = body.SlideID
		question = strings.TrimSpace(body.Question)
		expectedPoints = strings.TrimSpace(body.ExpectedPoints)
		userTranscript = strings.TrimSpace(body.AnswerText)
		lang = strings.TrimSpace(body.Language)
		if lang == "" {
			lang = "hi-IN"
		}
	}

	if slideID <= 0 {
		writeError(w, http.StatusBadRequest, "slide_id is required")
		return
	}
	if userTranscript == "" {
		writeError(w, http.StatusBadRequest, "empty student answer")
		return
	}

	slide, err := s.db.GetSlide(r.Context(), slideID)
	if err != nil {
		writeError(w, http.StatusNotFound, "slide not found")
		return
	}

	prismRes, err := s.client.ScorePrism(r.Context(), map[string]string{
		"slide_ocr":        slide.OCRMarkdown,
		"slide_transcript": slide.TranscriptText,
		"question":         question,
		"expected_points":  expectedPoints,
		"student_answer":   userTranscript,
	}, map[string]sarvam.PrismQuestion{
		"recall_grade": {
			Type:         "choice",
			Instructions: "How accurately did the student answer the technical recall question based on the slide?",
			Criteria: map[string]string{
				"mastered": "Accurately covers the core concept and key technical details from the slide.",
				"partial":  "Captures part of the concept correctly but misses an important detail or nuance.",
				"missed":   "Incorrect, vague, or unrelated answer.",
			},
		},
		"needs_review": {
			Type:         "noul",
			Instructions: "Should the student jump back and re-watch this lecture timestamp?",
		},
	})
	if err != nil || prismRes.HTTPStatus != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("sarvam prism scoring failed (HTTP %d): %s", prismRes.HTTPStatus, prismRes.ErrorBody))
		return
	}

	var parsed struct {
		Answers struct {
			RecallGrade struct {
				Choice        string             `json:"choice"`
				Confidence    float64            `json:"confidence"`
				Probabilities map[string]float64 `json:"probabilities"`
			} `json:"recall_grade"`
			NeedsReview struct {
				Noul float64 `json:"noul"`
			} `json:"needs_review"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(prismRes.RawJSON, &parsed); err != nil {
		writeError(w, http.StatusBadGateway, "failed to parse sarvam prism response")
		return
	}

	verdict := parsed.Answers.RecallGrade.Choice
	probsJSON, _ := json.Marshal(parsed.Answers.RecallGrade.Probabilities)
	attemptID, _ := s.db.InsertDrillAttempt(r.Context(), storage.DrillAttempt{
		LectureID:      slide.LectureID,
		SlideID:        slide.ID,
		Question:       question,
		ExpectedPoints: expectedPoints,
		UserTranscript: userTranscript,
		PrismProbsJSON: probsJSON,
		Verdict:        verdict,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"attempt_id":        attemptID,
		"slide_id":          slide.ID,
		"slide_index":       slide.SlideIndex,
		"jump_to_sec":       slide.StartSec,
		"user_transcript":   userTranscript,
		"verdict":           verdict,
		"confidence":        parsed.Answers.RecallGrade.Confidence,
		"probabilities":     parsed.Answers.RecallGrade.Probabilities,
		"needs_review_prob": parsed.Answers.NeedsReview.Noul,
		"prism_latency_ms":  prismRes.LatencyMS,
	})
}

func (s *Server) handleListDrillAttempts(w http.ResponseWriter, r *http.Request) {
	lectureID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	attempts, err := s.db.ListDrillAttempts(r.Context(), lectureID, 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load drill attempts")
		return
	}
	if attempts == nil {
		attempts = []storage.DrillAttempt{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"attempts": attempts})
}

func parseDrillJSON(raw string, fallbackSlide *storage.Slide) (question, expectedPoints string) {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, "{"); idx >= 0 {
		if end := strings.LastIndex(s, "}"); end > idx {
			s = s[idx : end+1]
		}
	}
	var parsed struct {
		Question       string `json:"question"`
		ExpectedPoints string `json:"expected_points"`
	}
	if json.Unmarshal([]byte(s), &parsed) == nil && strings.TrimSpace(parsed.Question) != "" {
		return strings.TrimSpace(parsed.Question), strings.TrimSpace(parsed.ExpectedPoints)
	}
	return fmt.Sprintf("What is the main technical concept explained on slide %d?", fallbackSlide.SlideIndex), fallbackSlide.OCRMarkdown
}

func convertTo16kWAV(ctx context.Context, inputBytes []byte, ext string) ([]byte, error) {
	if ext == "" {
		ext = ".webm"
	}
	inFile, err := os.CreateTemp("", "svarfuzz-in-*"+ext)
	if err != nil {
		return nil, err
	}
	inPath := inFile.Name()
	defer os.Remove(inPath)
	if _, err := inFile.Write(inputBytes); err != nil {
		_ = inFile.Close()
		return nil, err
	}
	_ = inFile.Close()

	outPath := inPath + ".wav"
	defer os.Remove(outPath)

	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-i", inPath,
		"-vn", "-ar", "16000", "-ac", "1",
		outPath,
	)
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(outPath)
}
