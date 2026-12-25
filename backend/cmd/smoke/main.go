package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/berzz26/svarfuzz/backend/internal/config"
	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "smoke failed: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	client := sarvam.NewClient(cfg.BaseURL, cfg.APIKey, sarvam.DefaultHTTPTimeout)

	fmt.Println("=== svarfuzz Lecture Drill Engine — Phase 0 6-Product Smoke Test ===")
	fmt.Println()

	// Check local media tools
	for _, bin := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		path, err := exec.LookPath(bin)
		if err != nil {
			fmt.Printf("  [TOOL] %s: MISSING\n", bin)
		} else {
			fmt.Printf("  [TOOL] %s: %s\n", bin, path)
		}
	}
	fmt.Println()

	// 1. Embeddings (embeddinggemma-2)
	fmt.Println("[1/6] Sarvam Embeddings (POST /v2/embeddings, embeddinggemma-2)")
	vecs, errBody, status, lat, err := client.Embed(ctx, []string{
		"title: none | text: Raft leader election uses randomized election timeouts to prevent split votes.",
	})
	if err != nil {
		fmt.Printf("      ERROR: %v\n", err)
	} else {
		dim := 0
		if len(vecs) > 0 {
			dim = len(vecs[0])
		}
		fmt.Printf("      HTTP %d | latency=%dms | vectors=%d | dim=%d\n", status, lat, len(vecs), dim)
		if errBody != "" {
			fmt.Printf("      error_body=%s\n", errBody)
		}
	}
	fmt.Println()

	// 2. Sarvam Prism (POST /v2/systemone)
	fmt.Println("[2/6] Sarvam Prism Decisions API (POST /v2/systemone, sarvam-prism)")
	prismRes, err := client.ScorePrism(ctx, map[string]string{
		"slide_truth":   "In Go, a deadlock happens when goroutines wait forever on locks held by each other in a cycle. Acquire mutexes in a consistent global order to prevent it.",
		"student_reply": "Deadlock occurs when two goroutines hold different mutexes and wait for each other forever.",
	}, map[string]sarvam.PrismQuestion{
		"recall_grade": {
			Type:         "choice",
			Instructions: "How accurately did the student recall the slide concept?",
			Criteria: map[string]string{
				"mastered": "Explained both the deadlock cycle condition and consistent global lock ordering prevention.",
				"partial":  "Explained the deadlock cycle condition but missed the lock ordering prevention strategy.",
				"missed":   "Incorrect or unrelated explanation of mutex deadlocks.",
			},
		},
		"needs_review": {
			Type:         "noul",
			Instructions: "Did the student miss the prevention strategy (consistent lock ordering)?",
		},
	})
	if err != nil {
		fmt.Printf("      ERROR: %v\n", err)
	} else {
		fmt.Printf("      HTTP %d | latency=%dms\n", prismRes.HTTPStatus, prismRes.LatencyMS)
		if len(prismRes.RawJSON) > 0 {
			var pretty bytes.Buffer
			_ = json.Indent(&pretty, prismRes.RawJSON, "      ", "  ")
			fmt.Printf("      response=%s\n", pretty.String())
		}
		if prismRes.ErrorBody != "" {
			fmt.Printf("      error_body=%s\n", prismRes.ErrorBody)
		}
	}
	fmt.Println()

	// 3. Sarvam 105B (POST /v2/chat/completions)
	fmt.Println("[3/6] Sarvam 105B (POST /v2/chat/completions, sarvam-105b)")
	chatRes, err := client.ChatComplete(ctx, []sarvam.ChatMessage{
		{Role: "system", Content: "You are a concise CS tutor for Indian students. Reply in Hinglish keeping English technical terms intact."},
		{Role: "user", Content: "Explain a Go mutex deadlock in 2 short sentences."},
	}, 1024)
	if err != nil {
		fmt.Printf("      ERROR: %v\n", err)
	} else {
		fmt.Printf("      HTTP %d | latency=%dms\n", chatRes.HTTPStatus, chatRes.LatencyMS)
		if chatRes.Content != "" {
			fmt.Printf("      reply=%q\n", strings.TrimSpace(chatRes.Content))
		}
		if chatRes.ErrorBody != "" {
			fmt.Printf("      error_body=%s\n", chatRes.ErrorBody)
		}
	}
	fmt.Println()

	// 4. Sarvam Vision / Document AI (POST /doc-ai/v1/job/parse)
	fmt.Println("[4/6] Sarvam Vision Document AI (POST /doc-ai/v1/job/parse)")
	pdfBytes := buildMinimalSlidePDF("Slide 1: Mutex Deadlock - Acquire locks in consistent global order.")
	docRes, err := client.SubmitDocAI(ctx, pdfBytes, "smoke_slide.pdf", "en-IN", "md")
	if err != nil {
		fmt.Printf("      ERROR: %v\n", err)
	} else {
		fmt.Printf("      HTTP %d | latency=%dms | job_id=%q | status=%q\n", docRes.HTTPStatus, docRes.LatencyMS, docRes.JobID, docRes.Status)
		fmt.Printf("      body=%s\n", docRes.RawBody)
	}
	fmt.Println()

	// 5. Bulbul v4 Flash TTS
	fmt.Println("[5/6] Bulbul v4 Flash TTS (POST /text-to-speech)")
	ttsRes, err := client.SynthesizeTTS(ctx, "Deadlock tab hota hai jab do goroutines ek dusre ke mutex ka wait karte hain.", "hi-IN", "ishita_enhi_customer_expressive")
	if err != nil {
		fmt.Printf("      ERROR: %v\n", err)
	} else {
		fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | wav_bytes=%d\n", ttsRes.HTTPStatus, ttsRes.LatencyMS, ttsRes.RequestID, len(ttsRes.AudioBytes))
		if ttsRes.ErrorBody != "" {
			fmt.Printf("      error_body=%s\n", ttsRes.ErrorBody)
		}
	}
	fmt.Println()

	// 6. Saaras v4 STT round-trip
	fmt.Println("[6/6] Saaras v4 STT (POST /speech-to-text)")
	if ttsRes == nil || len(ttsRes.AudioBytes) == 0 {
		fmt.Println("      skipped: no WAV bytes from [5/6]")
	} else {
		sttRes, err := client.TranscribeSTT(ctx, ttsRes.AudioBytes, "smoke.wav", "codemix", "hi-IN")
		if err != nil {
			fmt.Printf("      ERROR: %v\n", err)
		} else {
			fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | lang=%q\n", sttRes.HTTPStatus, sttRes.LatencyMS, sttRes.RequestID, sttRes.LanguageCode)
			if sttRes.Transcript != "" {
				fmt.Printf("      transcript=%q\n", strings.TrimSpace(sttRes.Transcript))
			}
			if sttRes.ErrorBody != "" {
				fmt.Printf("      error_body=%s\n", sttRes.ErrorBody)
			}
		}
	}

	fmt.Println()
	fmt.Println("=== Phase 0 Smoke Test Complete ===")
	return nil
}

// buildMinimalSlidePDF creates a valid 1-page PDF containing plain text for smoke testing Doc AI.
func buildMinimalSlidePDF(text string) []byte {
	stream := fmt.Sprintf("BT\n/F1 18 Tf\n72 720 Td\n(%s) Tj\nET\n", text)
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /MediaBox [0 0 612 792] /Contents 5 0 R >>\nendobj\n",
		"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		fmt.Sprintf("5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(stream), stream),
	}

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, obj := range objs {
		offsets[i+1] = b.Len()
		b.WriteString(obj)
	}
	xrefOffset := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefOffset)
	return b.Bytes()
}
