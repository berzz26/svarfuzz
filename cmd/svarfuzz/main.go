package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/berzz26/svarfuzz/internal/config"
	"github.com/berzz26/svarfuzz/internal/sarvam"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "smoke":
		if err := runSmoke(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "smoke failed: %v\n", err)
			os.Exit(1)
		}
	case "-h", "--help", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("svarfuzz — Adversarial Chaos & Telemetry Harness for Sarvam's Preview TTS Model")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  svarfuzz smoke      Run 4-call connectivity smoke test (Preview REST, Preview Stream, Flash REST, Saaras STT)")
	fmt.Println()
	fmt.Println("Upcoming subcommands (Phases 1-4): run, serve, report, list-runs")
}

func runSmoke(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(cfg.CacheDir, 0o750); err != nil {
		return fmt.Errorf("create cache dir: %w", err)
	}

	client := sarvam.NewClient(cfg.BaseURL, cfg.APIKey, sarvam.DefaultHTTPTimeout)

	const (
		smokeText    = "<happy> Hello! Welcome to our audio telemetry smoke test."
		smokeLang    = "en-IN"
		smokeSpeaker = "aparna_en_companion"
	)

	fmt.Println("=== svarfuzz Phase 0 Smoke Test (4 live calls) ===")
	fmt.Println()

	// 1. Preview TTS REST
	fmt.Printf("[1/4] %s — REST (/text-to-speech)\n", config.PreviewModelLabel)
	previewREST, err := client.SynthesizeREST(ctx, sarvam.TTSRequest{
		Model:            cfg.PreviewTTSModel,
		Text:             smokeText,
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "wav",
	})
	if err != nil {
		return fmt.Errorf("preview REST: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | b64_len=%d | decoded_bytes=%d | warnings=%v\n",
		previewREST.HTTPStatus, previewREST.LatencyMS, previewREST.RequestID,
		previewREST.Base64Length, len(previewREST.AudioBytes), previewREST.Warnings)
	if previewREST.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", previewREST.ErrorBody)
	}
	if sarvam.IsFatalStatus(previewREST.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", previewREST.HTTPStatus)
	}

	var smokeClipPath string
	if previewREST.HTTPStatus == 200 && len(previewREST.AudioBytes) > 0 {
		smokeClipPath = filepath.Join(cfg.CacheDir, "smoke_preview.wav")
		if err := os.WriteFile(smokeClipPath, previewREST.AudioBytes, 0o640); err != nil {
			return fmt.Errorf("save smoke clip: %w", err)
		}
		fmt.Printf("      saved clip -> %s\n", smokeClipPath)
	}
	fmt.Println()

	// 2. Preview TTS HTTP Stream
	fmt.Printf("[2/4] %s — HTTP Stream (/text-to-speech/stream)\n", config.PreviewModelLabel)
	previewStream, err := client.SynthesizeStream(ctx, sarvam.TTSRequest{
		Model:            cfg.PreviewTTSModel,
		Text:             smokeText,
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "mp3",
	})
	if err != nil {
		return fmt.Errorf("preview Stream: %w", err)
	}
	fmt.Printf("      HTTP %d | ttft=%dms | total=%dms | chunks=%d | jitter=%.2fms | bytes=%d | x-tts-warnings=%v\n",
		previewStream.HTTPStatus, previewStream.TTFTMS, previewStream.LatencyMS,
		previewStream.ChunkCount, previewStream.ChunkJitterMS, len(previewStream.AudioBytes), previewStream.Warnings)
	if previewStream.HTTPStatus == 400 {
		fmt.Printf("      note: HTTP 400 on /stream (streaming may be disabled on this account): %s\n", previewStream.ErrorBody)
	} else if previewStream.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", previewStream.ErrorBody)
	}
	if sarvam.IsFatalStatus(previewStream.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", previewStream.HTTPStatus)
	}
	fmt.Println()

	// 3. Baseline TTS (bulbul:v4-flash) REST
	fmt.Printf("[3/4] %s — REST Baseline (/text-to-speech)\n", cfg.DisplayModel(cfg.BaselineTTS))
	flashREST, err := client.SynthesizeREST(ctx, sarvam.TTSRequest{
		Model:            cfg.BaselineTTS,
		Text:             "Hello! Welcome to our audio telemetry smoke test.",
		LanguageCode:     smokeLang,
		Speaker:          smokeSpeaker,
		OutputAudioCodec: "wav",
	})
	if err != nil {
		return fmt.Errorf("baseline REST: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | b64_len=%d | decoded_bytes=%d | warnings=%v\n",
		flashREST.HTTPStatus, flashREST.LatencyMS, flashREST.RequestID,
		flashREST.Base64Length, len(flashREST.AudioBytes), flashREST.Warnings)
	if flashREST.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", flashREST.ErrorBody)
	}
	if sarvam.IsFatalStatus(flashREST.HTTPStatus) {
		return fmt.Errorf("halting immediately on fatal HTTP %d", flashREST.HTTPStatus)
	}
	fmt.Println()

	// 4. Saaras STT Round-Trip (feeding back the saved Preview TTS clip)
	fmt.Printf("[4/4] %s — REST STT Round-Trip (/speech-to-text)\n", cfg.STTModel)
	if len(previewREST.AudioBytes) == 0 {
		fmt.Println("      skipped: no Preview TTS audio bytes available from step [1/4]")
		return nil
	}

	sttRes, err := client.TranscribeREST(ctx, sarvam.STTRequest{
		Model:        cfg.STTModel,
		Mode:         "verbatim",
		LanguageCode: smokeLang,
		Filename:     filepath.Base(smokeClipPath),
		AudioBytes:   previewREST.AudioBytes,
	})
	if err != nil {
		return fmt.Errorf("saaras STT: %w", err)
	}
	fmt.Printf("      HTTP %d | latency=%dms | request_id=%q | detected_lang=%q\n",
		sttRes.HTTPStatus, sttRes.LatencyMS, sttRes.RequestID, sttRes.LanguageCode)
	if sttRes.Transcript != "" {
		fmt.Printf("      transcript=%q\n", strings.TrimSpace(sttRes.Transcript))
	}
	if sttRes.ErrorBody != "" {
		fmt.Printf("      error_body=%s\n", sttRes.ErrorBody)
	}

	fmt.Println()
	fmt.Println("=== Smoke test complete ===")
	return nil
}
