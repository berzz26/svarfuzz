package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
	"github.com/google/uuid"
)

var allowedTutorLangs = map[string]string{
	"en-IN": "English",
	"hi-IN": "Hinglish (Hindi mixed naturally with English technical terms)",
	"gu-IN": "Gujlish (Gujarati mixed naturally with English technical terms)",
	"ta-IN": "Tanglish (Tamil mixed naturally with English technical terms)",
	"te-IN": "Telugu mixed naturally with English technical terms",
	"kn-IN": "Kannada mixed naturally with English technical terms",
	"ml-IN": "Malayalam mixed naturally with English technical terms",
	"mr-IN": "Marathi mixed naturally with English technical terms",
	"bn-IN": "Bengali mixed naturally with English technical terms",
	"pa-IN": "Punjabi mixed naturally with English technical terms",
	"od-IN": "Odia mixed naturally with English technical terms",
}

func speakerForLang(lang string) string {
	switch lang {
	case "hi-IN", "gu-IN", "mr-IN", "bn-IN", "pa-IN", "od-IN":
		return "ishita_enhi_customer_expressive"
	case "ta-IN":
		return "gokul_ta_narration"
	case "te-IN":
		return "kavitha_te_narration"
	case "kn-IN":
		return "suchitra_kn_narration"
	default:
		return "aparna_en_companion"
	}
}

type searchResultDTO struct {
	storage.SlideSearchResult
	ImageURL string `json:"image_url"`
}

func (s *Server) handleSearchLecture(w http.ResponseWriter, r *http.Request) {
	lectureID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lecture id")
		return
	}
	var body struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "query must not be empty")
		return
	}
	if utf8.RuneCountInString(query) > 500 {
		writeError(w, http.StatusBadRequest, "query must be <= 500 characters")
		return
	}
	limit := body.Limit
	if limit <= 0 || limit > 15 {
		limit = 5
	}

	vecs, errBody, status, _, err := s.client.Embed(r.Context(), []string{"task: search result | query: " + query})
	if err != nil || status != http.StatusOK || len(vecs) == 0 || len(vecs[0]) != 768 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("embedding failed (HTTP %d): %s", status, errBody))
		return
	}

	results, err := s.db.SearchSlides(r.Context(), lectureID, vecs[0], limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "vector search failed")
		return
	}
	out := make([]searchResultDTO, 0, len(results))
	for _, res := range results {
		out = append(out, searchResultDTO{
			SlideSearchResult: res,
			ImageURL:          fmt.Sprintf("/media/slides/%d", res.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"query":   query,
		"results": out,
	})
}

func (s *Server) handleExplainSlide(w http.ResponseWriter, r *http.Request) {
	slideID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || slideID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid slide id")
		return
	}
	var body struct {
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
	langLabel, ok := allowedTutorLangs[lang]
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported language code")
		return
	}

	// Serve from Postgres + disk cache first (0 API credits on replay).
	if cached, err := s.db.GetCachedExplanation(r.Context(), slideID, lang); err == nil && cached != nil {
		audioURL := ""
		if cached.AudioPath != "" {
			if _, statErr := os.Stat(cached.AudioPath); statErr == nil {
				audioURL = "/media/audio/" + filepath.Base(cached.AudioPath)
			}
		}
		if cached.ExplanationText != "" && audioURL != "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"slide_id":         slideID,
				"language":         lang,
				"explanation_text": cached.ExplanationText,
				"audio_url":        audioURL,
				"cached":           true,
			})
			return
		}
	}

	slide, err := s.db.GetSlide(r.Context(), slideID)
	if err != nil {
		writeError(w, http.StatusNotFound, "slide not found")
		return
	}

	prompt := fmt.Sprintf(
		"Explain this lecture slide clearly in %s. Keep English technical/CS terms intact. Write 2 to 3 crisp spoken sentences totaling under 380 characters, with no markdown bullets or formatting.\n\nSlide OCR:\n%s\n\nTranscript:\n%s",
		langLabel, slide.OCRMarkdown, slide.TranscriptText,
	)

	chatRes, err := s.client.ChatComplete(r.Context(), []sarvam.ChatMessage{
		{Role: "system", Content: "You are a sharp, friendly CS tutor for Indian engineering students. Output only the spoken explanation."},
		{Role: "user", Content: prompt},
	}, 2048)
	if err != nil || chatRes.HTTPStatus != http.StatusOK || strings.TrimSpace(chatRes.Content) == "" {
		writeError(w, http.StatusBadGateway, "failed to generate explanation")
		return
	}

	explanation := strings.TrimSpace(chatRes.Content)
	ttsText := truncateRunes(explanation, 470)

	audioPath := ""
	audioURL := ""
	ttsRes, ttsErr := s.client.SynthesizeTTS(r.Context(), ttsText, lang, speakerForLang(lang))
	if ttsErr == nil && ttsRes.HTTPStatus == http.StatusOK && len(ttsRes.AudioBytes) > 0 {
		filename := fmt.Sprintf("explain_%d_%s.wav", slideID, strings.ReplaceAll(lang, "-", "_"))
		dst := filepath.Join(s.absDataDir, "audio", filename)
		if err := os.WriteFile(dst, ttsRes.AudioBytes, 0o640); err == nil {
			audioPath = dst
			audioURL = "/media/audio/" + filename
		}
	}

	_ = s.db.UpsertCachedExplanation(r.Context(), slideID, lang, explanation, audioPath)

	writeJSON(w, http.StatusOK, map[string]any{
		"slide_id":         slideID,
		"language":         lang,
		"explanation_text": explanation,
		"audio_url":        audioURL,
		"cached":           false,
	})
}

func truncateRunes(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(rs[:maxRunes]))
}
