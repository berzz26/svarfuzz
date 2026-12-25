package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const (
	// SilentFloorDB clamps -inf/NaN loudness values so Postgres DOUBLE PRECISION always stays finite.
	SilentFloorDB = -91.0
	// ClippingThresholdDB flags digital distortion when peak level hits or nears 0 dBFS.
	ClippingThresholdDB = -0.2
	// DefaultWindowMS is the time-slice width used for loudness fade curves.
	DefaultWindowMS = 500
)

var (
	meanVolRe   = regexp.MustCompile(`mean_volume:\s*([+-]?[0-9]+(?:\.[0-9]+)?|-?inf|nan)\s*dB`)
	maxVolRe    = regexp.MustCompile(`max_volume:\s*([+-]?[0-9]+(?:\.[0-9]+)?|-?inf|nan)\s*dB`)
	rmsLevelRe  = regexp.MustCompile(`lavfi\.astats\.Overall\.RMS_level=([+-]?[0-9]+(?:\.[0-9]+)?|-?inf|nan)`)
	peakLevelRe = regexp.MustCompile(`lavfi\.astats\.Overall\.Peak_level=([+-]?[0-9]+(?:\.[0-9]+)?|-?inf|nan)`)
)

// ProbeResult holds ffprobe container/stream decode verification results.
type ProbeResult struct {
	DecodedOK  bool   `json:"decoded_ok"`
	CodecName  string `json:"codec_name"`
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// VolumeResult holds aggregate loudness metrics from ffmpeg volumedetect.
type VolumeResult struct {
	MeanDB           float64 `json:"mean_db"`
	MaxDB            float64 `json:"max_db"`
	ClippingDetected bool    `json:"clipping_detected"`
}

// WindowMetric holds a single time-sliced loudness measurement (in dBFS).
type WindowMetric struct {
	WindowIndex int     `json:"window_index"`
	StartMS     int64   `json:"start_ms"`
	EndMS       int64   `json:"end_ms"`
	MeanDB      float64 `json:"mean_db"`
	MaxDB       float64 `json:"max_db"`
}

// Probe runs ffprobe to verify that audioPath decodes cleanly and extracts stream metadata.
// If ffprobe rejects the file (e.g. corrupt payload or headerless PCM), DecodedOK is false.
func Probe(ctx context.Context, audioPath string) (*ProbeResult, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		audioPath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = err.Error()
		}
		return &ProbeResult{
			DecodedOK: false,
			Error:     errText,
		}, nil
	}

	var raw struct {
		Streams []struct {
			CodecName  string `json:"codec_name"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
			Duration   string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return &ProbeResult{
			DecodedOK: false,
			Error:     fmt.Sprintf("parse ffprobe json: %v", err),
		}, nil
	}
	if len(raw.Streams) == 0 {
		return &ProbeResult{
			DecodedOK: false,
			Error:     "no audio streams found",
		}, nil
	}

	st := raw.Streams[0]
	sr, _ := strconv.Atoi(st.SampleRate)
	durStr := raw.Format.Duration
	if durStr == "" {
		durStr = st.Duration
	}
	var durMS int64
	if durSec, err := strconv.ParseFloat(durStr, 64); err == nil && durSec > 0 {
		durMS = int64(math.Round(durSec * 1000.0))
	}

	return &ProbeResult{
		DecodedOK:  true,
		CodecName:  st.CodecName,
		SampleRate: sr,
		Channels:   st.Channels,
		DurationMS: durMS,
	}, nil
}

// DetectVolume runs ffmpeg volumedetect and returns mean/peak loudness in dBFS.
func DetectVolume(ctx context.Context, audioPath string) (*VolumeResult, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-nostats",
		"-i", audioPath,
		"-af", "volumedetect",
		"-f", "null",
		"-",
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg volumedetect failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	out := stderr.String()
	meanMatch := meanVolRe.FindStringSubmatch(out)
	maxMatch := maxVolRe.FindStringSubmatch(out)
	if len(meanMatch) < 2 || len(maxMatch) < 2 {
		return nil, fmt.Errorf("volumedetect output missing volume lines")
	}

	meanDB := parseClampDB(meanMatch[1])
	maxDB := parseClampDB(maxMatch[1])

	return &VolumeResult{
		MeanDB:           meanDB,
		MaxDB:            maxDB,
		ClippingDetected: maxDB >= ClippingThresholdDB,
	}, nil
}

// ExtractWindows computes windowed RMS (mean) and peak loudness over windowMS slices
// using a single piped FFmpeg pass (no temp files written to disk).
func ExtractWindows(ctx context.Context, audioPath string, windowMS int) ([]WindowMetric, error) {
	if windowMS <= 0 {
		windowMS = DefaultWindowMS
	}
	samples := 16000 * windowMS / 1000
	filter := fmt.Sprintf("aresample=16000,asetnsamples=n=%d:p=0,astats=metadata=1:reset=1,ametadata=print:file=-", samples)

	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-nostats",
		"-i", audioPath,
		"-af", filter,
		"-f", "null",
		"-",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg ExtractWindows failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var windows []WindowMetric
	var current *WindowMetric

	lines := strings.Split(stdout.String(), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "frame:") {
			if current != nil {
				windows = append(windows, *current)
			}
			idx := len(windows)
			current = &WindowMetric{
				WindowIndex: idx,
				StartMS:     int64(idx * windowMS),
				EndMS:       int64((idx + 1) * windowMS),
				MeanDB:      SilentFloorDB,
				MaxDB:       SilentFloorDB,
			}
			continue
		}
		if current == nil {
			continue
		}
		if m := rmsLevelRe.FindStringSubmatch(line); len(m) == 2 {
			current.MeanDB = parseClampDB(m[1])
		} else if m := peakLevelRe.FindStringSubmatch(line); len(m) == 2 {
			current.MaxDB = parseClampDB(m[1])
		}
	}
	if current != nil {
		windows = append(windows, *current)
	}
	return windows, nil
}

func parseClampDB(raw string) float64 {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "-inf" || s == "inf" || s == "nan" {
		return SilentFloorDB
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return SilentFloorDB
	}
	if v < SilentFloorDB {
		return SilentFloorDB
	}
	return v
}
