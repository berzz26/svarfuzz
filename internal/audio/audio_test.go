package audio

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"testing"
)

func genTone(t *testing.T, outPath, duration, volume string) {
	t.Helper()
	cmd := exec.Command("ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration="+duration+":sample_rate=16000",
		"-af", "volume="+volume,
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg genTone failed: %v (%s)", err, string(out))
	}
}

func TestProbeVolumeAndWindows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	normalPath := filepath.Join(dir, "normal.wav")
	clippedPath := filepath.Join(dir, "clipped.wav")

	genTone(t, normalPath, "2.0", "-12dB")
	genTone(t, clippedPath, "1.0", "+24dB")

	// Probe normal tone
	pr, err := Probe(ctx, normalPath)
	if err != nil {
		t.Fatalf("Probe normal: %v", err)
	}
	if !pr.DecodedOK {
		t.Fatalf("expected DecodedOK=true, err=%s", pr.Error)
	}
	if pr.SampleRate != 16000 {
		t.Fatalf("expected SampleRate=16000, got %d", pr.SampleRate)
	}
	if pr.DurationMS < 1900 || pr.DurationMS > 2100 {
		t.Fatalf("expected DurationMS in [1900, 2100], got %d", pr.DurationMS)
	}

	// DetectVolume normal vs clipped
	volNormal, err := DetectVolume(ctx, normalPath)
	if err != nil {
		t.Fatalf("DetectVolume normal: %v", err)
	}
	if volNormal.ClippingDetected {
		t.Fatalf("expected normal tone not clipped, got max_db=%.2f", volNormal.MaxDB)
	}

	volClipped, err := DetectVolume(ctx, clippedPath)
	if err != nil {
		t.Fatalf("DetectVolume clipped: %v", err)
	}
	if !volClipped.ClippingDetected {
		t.Fatalf("expected clipped tone flagged as clipping, got max_db=%.2f", volClipped.MaxDB)
	}

	// ExtractWindows at 500ms on 2.0s clip -> 4 windows
	windows, err := ExtractWindows(ctx, normalPath, 500)
	if err != nil {
		t.Fatalf("ExtractWindows: %v", err)
	}
	if len(windows) != 4 {
		t.Fatalf("expected 4 windows for 2s clip at 500ms, got %d", len(windows))
	}
	for _, w := range windows {
		if math.IsNaN(w.MeanDB) || math.IsInf(w.MeanDB, 0) || math.IsNaN(w.MaxDB) || math.IsInf(w.MaxDB, 0) {
			t.Fatalf("window %d had non-finite dB values: %+v", w.WindowIndex, w)
		}
		if w.MeanDB <= SilentFloorDB {
			t.Fatalf("window %d unexpectedly silent: %+v", w.WindowIndex, w)
		}
	}
}
