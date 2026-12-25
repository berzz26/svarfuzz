package ingest

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
	"github.com/google/uuid"
)

// ProgressEvent is emitted at each stage of lecture ingestion (and streamed over SSE in Phase 2).
type ProgressEvent struct {
	LectureID   string `json:"lecture_id"`
	Stage       string `json:"stage"`
	Percent     int    `json:"percent"`
	Message     string `json:"message"`
	SlideIndex  int    `json:"slide_index,omitempty"`
	TotalSlides int    `json:"total_slides,omitempty"`
}

// IngestRequest describes either a YouTube URL or a local MP4 file to ingest.
type IngestRequest struct {
	LectureID  uuid.UUID
	SourceType string // "youtube" or "upload"
	SourceURL  string
	LocalPath  string
	Title      string
	Language   string // e.g., "en-IN", "hi-IN"
	MaxSlides  int
}

// Pipeline orchestrates Video -> Scene Slides -> Single-PDF Vision OCR -> Saaras STT -> pgvector HNSW.
type Pipeline struct {
	client  *sarvam.Client
	db      *storage.DB
	dataDir string
}

// NewPipeline creates a lecture ingestion pipeline rooted at dataDir.
func NewPipeline(client *sarvam.Client, db *storage.DB, dataDir string) *Pipeline {
	if dataDir == "" {
		dataDir = "./data"
	}
	return &Pipeline{client: client, db: db, dataDir: dataDir}
}

// Ingest executes all 6 stages end-to-end and returns the ready Lecture row.
func (p *Pipeline) Ingest(ctx context.Context, req IngestRequest, onProgress func(ProgressEvent)) (*storage.Lecture, error) {
	if req.Language == "" {
		req.Language = "en-IN"
	}
	if req.MaxSlides <= 0 {
		req.MaxSlides = DefaultMaxSlides
	}
	if req.Title == "" {
		req.Title = "Untitled Lecture"
	}
	if req.LectureID == uuid.Nil {
		req.LectureID = uuid.New()
	}

	emit := func(stage string, pct int, msg string, idx, total int) {
		if onProgress != nil {
			onProgress(ProgressEvent{
				LectureID:   req.LectureID.String(),
				Stage:       stage,
				Percent:     pct,
				Message:     msg,
				SlideIndex:  idx,
				TotalSlides: total,
			})
		}
	}

	lecDir := filepath.Join(p.dataDir, "lectures", req.LectureID.String())
	slidesDir := filepath.Join(lecDir, "slides")
	audioDir := filepath.Join(lecDir, "audio")
	if err := os.MkdirAll(slidesDir, 0o750); err != nil {
		return nil, fmt.Errorf("create lecture dir: %w", err)
	}

	lec, err := p.db.CreateLecture(ctx, storage.Lecture{
		ID:         req.LectureID,
		Title:      req.Title,
		SourceType: req.SourceType,
		SourceURL:  req.SourceURL,
		Language:   req.Language,
		Status:     "ingesting",
	})
	if err != nil {
		return nil, err
	}

	fail := func(cause error) (*storage.Lecture, error) {
		_ = p.db.UpdateLectureStatus(context.Background(), lec.ID, "failed", "", "", 0, 0, cause.Error())
		emit("failed", 0, cause.Error(), 0, 0)
		return lec, cause
	}

	// Stage 1: Acquire video
	emit("download", 10, "Acquiring lecture video...", 0, 0)
	var videoPath string
	if req.SourceType == "youtube" {
		dlPath, ytTitle, err := DownloadYouTube(ctx, req.SourceURL, lecDir)
		if err != nil {
			return fail(err)
		}
		videoPath = dlPath
		if ytTitle != "" && (req.Title == "" || req.Title == "Untitled Lecture") {
			req.Title = ytTitle
		}
	} else {
		dst := filepath.Join(lecDir, "video.mp4")
		if err := copyFile(req.LocalPath, dst); err != nil {
			return fail(fmt.Errorf("copy local video: %w", err))
		}
		videoPath = dst
	}

	durSec, err := ProbeDuration(ctx, videoPath)
	if err != nil {
		return fail(err)
	}
	_ = p.db.UpdateLectureStatus(ctx, lec.ID, "ingesting", req.Title, videoPath, durSec, 0, "")

	// Stage 2: Extract scene-change slides + bundle into single PDF
	emit("slides", 30, "Detecting slide & code changes with FFmpeg...", 0, 0)
	extracted, err := ExtractChangedSlides(ctx, videoPath, slidesDir, DefaultSceneThreshold, DefaultMinGapSec, req.MaxSlides)
	if err != nil {
		return fail(err)
	}
	if len(extracted) == 0 {
		return fail(fmt.Errorf("no slide frames extracted from video"))
	}

	jpegPaths := make([]string, len(extracted))
	for i, s := range extracted {
		jpegPaths[i] = s.ImagePath
	}
	pdfPath := filepath.Join(lecDir, "slides.pdf")
	if err := BundleJPEGsToPDF(jpegPaths, pdfPath); err != nil {
		return fail(err)
	}

	// Stage 3: Batch OCR via Sarvam Vision (single multi-page PDF)
	emit("vision", 50, fmt.Sprintf("Running Sarvam Vision OCR on %d slides (1 PDF batch)...", len(extracted)), 0, len(extracted))
	var ocrPages []string
	if pdfBytes, readErr := os.ReadFile(pdfPath); readErr == nil {
		pages, jobID, ocrErr := p.client.ParsePDFAndExtractPages(ctx, pdfBytes, "slides.pdf", req.Language)
		if ocrErr != nil {
			emit("vision_warn", 55, fmt.Sprintf("Vision OCR warning (continuing with STT): %v", ocrErr), 0, len(extracted))
		} else {
			ocrPages = pages
			emit("vision_done", 58, fmt.Sprintf("Vision OCR job %s completed (%d page(s) parsed)", jobID, len(pages)), 0, len(extracted))
		}
	}

	// Stage 4: Audio STT per slide window via Saaras v4 + clean up temp WAV chunks
	transcripts := make([]string, len(extracted))
	for i, s := range extracted {
		emit("stt", 60+int(float64(i)/float64(len(extracted))*20), fmt.Sprintf("Transcribing audio for slide %d/%d...", i+1, len(extracted)), i+1, len(extracted))
		chunks, sliceErr := SliceAudioChunks(ctx, videoPath, audioDir, s.StartSec, s.EndSec)
		if sliceErr != nil {
			continue
		}
		var parts []string
		for _, ch := range chunks {
			wavBytes, rErr := os.ReadFile(ch)
			if rErr == nil && len(wavBytes) > 0 {
				sttRes, sttErr := p.client.TranscribeSTT(ctx, wavBytes, filepath.Base(ch), "codemix", req.Language)
				if sttErr == nil && sttRes.HTTPStatus == 200 && strings.TrimSpace(sttRes.Transcript) != "" {
					parts = append(parts, strings.TrimSpace(sttRes.Transcript))
				}
			}
			_ = os.Remove(ch) // Keep kepler disk clean
		}
		transcripts[i] = strings.Join(parts, " ")
	}
	_ = os.RemoveAll(audioDir)

	// Stage 5: Combine OCR + transcript, embed via Sarvam /v2/embeddings, upsert into pgvector
	emit("embed", 85, fmt.Sprintf("Generating 768-dim embeddings for %d slides...", len(extracted)), 0, len(extracted))
	combinedList := make([]string, len(extracted))
	embedInputs := make([]string, len(extracted))
	for i := range extracted {
		ocr := ""
		if i < len(ocrPages) {
			ocr = strings.TrimSpace(ocrPages[i])
		}
		tr := strings.TrimSpace(transcripts[i])
		combined := strings.TrimSpace(fmt.Sprintf("Slide %d OCR:\n%s\n\nSpoken Transcript:\n%s", i+1, ocr, tr))
		if combined == "" {
			combined = fmt.Sprintf("Slide %d (%.1fs - %.1fs)", i+1, extracted[i].StartSec, extracted[i].EndSec)
		}
		combinedList[i] = combined
		embedInputs[i] = "title: none | text: " + combined
	}

	vectors, _, status, _, embedErr := p.client.Embed(ctx, embedInputs)
	if embedErr != nil || status != 200 || len(vectors) != len(extracted) {
		// Log cleanly and still save slides so debugging is easy
		emit("embed_warn", 90, fmt.Sprintf("Embedding warning: status=%d err=%v", status, embedErr), 0, len(extracted))
	}

	for i, s := range extracted {
		ocr := ""
		if i < len(ocrPages) {
			ocr = strings.TrimSpace(ocrPages[i])
		}
		var vec []float32
		if i < len(vectors) && len(vectors[i]) == 768 {
			vec = vectors[i]
		}
		_, err := p.db.UpsertSlide(ctx, storage.Slide{
			LectureID:      lec.ID,
			SlideIndex:     s.Index,
			StartSec:       s.StartSec,
			EndSec:         s.EndSec,
			ImagePath:      s.ImagePath,
			OCRMarkdown:    ocr,
			TranscriptText: transcripts[i],
			CombinedText:   combinedList[i],
		}, vec)
		if err != nil {
			return fail(err)
		}
	}

	if err := p.db.UpdateLectureStatus(ctx, lec.ID, "ready", req.Title, videoPath, durSec, len(extracted), ""); err != nil {
		return fail(err)
	}
	lec.Status = "ready"
	lec.Title = req.Title
	lec.VideoPath = videoPath
	lec.DurationSec = durSec
	lec.SlideCount = len(extracted)

	emit("ready", 100, fmt.Sprintf("Lecture ready! Indexed %d slides with pgvector HNSW.", len(extracted)), len(extracted), len(extracted))
	return lec, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
