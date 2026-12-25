package ingest

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMediaExtractSliceAndPDF(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	videoPath := filepath.Join(dir, "two_scenes.mp4")

	// Synthesize a 6-second video: 3s red scene + 3s blue scene + 440Hz tone.
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=red:s=640x360:d=3:r=10",
		"-f", "lavfi", "-i", "color=c=blue:s=640x360:d=3:r=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6:sample_rate=16000",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0[v]",
		"-map", "[v]", "-map", "2:a",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		videoPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synth failed: %v (%s)", err, string(out))
	}

	dur, err := ProbeDuration(ctx, videoPath)
	if err != nil {
		t.Fatalf("ProbeDuration: %v", err)
	}
	if dur < 5.5 || dur > 6.5 {
		t.Fatalf("expected duration ~6s, got %.2fs", dur)
	}

	slidesDir := filepath.Join(dir, "slides")
	slides, err := ExtractChangedSlides(ctx, videoPath, slidesDir, 0.25, 1.0, 10)
	if err != nil {
		t.Fatalf("ExtractChangedSlides: %v", err)
	}
	if len(slides) != 2 {
		t.Fatalf("expected 2 extracted slides, got %d (%+v)", len(slides), slides)
	}
	if slides[1].StartSec < 2.5 || slides[1].StartSec > 3.5 {
		t.Fatalf("expected slide 2 around 3s, got %.2fs", slides[1].StartSec)
	}

	chunks, err := SliceAudioChunks(ctx, videoPath, filepath.Join(dir, "audio"), 0, 3)
	if err != nil || len(chunks) != 1 {
		t.Fatalf("expected 1 audio chunk, got %d (err=%v)", len(chunks), err)
	}

	pdfPath := filepath.Join(dir, "slides.pdf")
	if err := BundleJPEGsToPDF([]string{slides[0].ImagePath, slides[1].ImagePath}, pdfPath); err != nil {
		t.Fatalf("BundleJPEGsToPDF: %v", err)
	}
	pdfBytes, err := os.ReadFile(pdfPath)
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) {
		t.Fatalf("missing PDF-1.4 header")
	}
	if !bytes.Contains(pdfBytes, []byte("/Count 2")) {
		t.Fatalf("expected /Count 2 in generated PDF")
	}
}
