package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	DefaultSceneThreshold = 0.28
	DefaultMinGapSec      = 4.0
	DefaultMaxSlides      = 40
	DefaultChunkSec       = 25.0 // safely under saaras:v4's 30s REST limit
)

var ptsTimeRe = regexp.MustCompile(`pts_time:([0-9]+(?:\.[0-9]+)?)`)

// ExtractedSlide describes one scene-change keyframe extracted from a lecture video.
type ExtractedSlide struct {
	Index     int
	StartSec  float64
	EndSec    float64
	ImagePath string
}

// DownloadYouTube downloads a lecture MP4 (up to 720p) via yt-dlp into outDir.
func DownloadYouTube(ctx context.Context, rawURL, outDir string) (videoPath string, title string, err error) {
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return "", "", errors.New("youtube URL must start with http:// or https://")
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return "", "", fmt.Errorf("create download dir: %w", err)
	}
	outTpl := filepath.Join(outDir, "video.%(ext)s")
	cmd := exec.CommandContext(ctx, "yt-dlp",
		"-f", "bestvideo[height<=720][ext=mp4]+bestaudio[ext=m4a]/best[height<=720][ext=mp4]/best[ext=mp4]",
		"--merge-output-format", "mp4",
		"--no-playlist",
		"--no-warnings",
		"--print-json",
		"-o", outTpl,
		rawURL,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("yt-dlp failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var meta struct {
		Title string `json:"title"`
	}
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "{") {
			_ = json.Unmarshal([]byte(line), &meta)
			break
		}
	}

	videoPath = filepath.Join(outDir, "video.mp4")
	if _, err := os.Stat(videoPath); err != nil {
		matches, _ := filepath.Glob(filepath.Join(outDir, "video.*"))
		if len(matches) == 0 {
			return "", meta.Title, errors.New("yt-dlp finished but output video file was not found")
		}
		videoPath = matches[0]
	}
	return videoPath, meta.Title, nil
}

// ProbeDuration returns total duration of videoPath in seconds via ffprobe.
func ProbeDuration(ctx context.Context, videoPath string) (float64, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		videoPath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("ffprobe duration failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(stdout.String()), 64)
	if err != nil || math.IsNaN(dur) || dur <= 0 {
		return 0, fmt.Errorf("invalid duration output %q", strings.TrimSpace(stdout.String()))
	}
	return dur, nil
}

// ExtractChangedSlides detects visual scene changes (slides, whiteboards, code editors)
// via FFmpeg, deduplicates rapid transitions, and returns ordered slide frames with timestamps.
func ExtractChangedSlides(ctx context.Context, videoPath, slidesDir string, sceneThreshold, minGapSec float64, maxSlides int) ([]ExtractedSlide, error) {
	if sceneThreshold <= 0 {
		sceneThreshold = DefaultSceneThreshold
	}
	if minGapSec < 0 {
		minGapSec = DefaultMinGapSec
	}
	if maxSlides <= 0 {
		maxSlides = DefaultMaxSlides
	}
	if err := os.MkdirAll(slidesDir, 0o750); err != nil {
		return nil, fmt.Errorf("create slides dir: %w", err)
	}

	totalDur, err := ProbeDuration(ctx, videoPath)
	if err != nil {
		return nil, err
	}

	// Remove any leftover raw frames.
	if old, _ := filepath.Glob(filepath.Join(slidesDir, "raw_*.jpg")); len(old) > 0 {
		for _, p := range old {
			_ = os.Remove(p)
		}
	}

	filter := fmt.Sprintf("select='eq(n,0)+gt(scene,%.2f)',showinfo", sceneThreshold)
	rawPattern := filepath.Join(slidesDir, "raw_%04d.jpg")
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-i", videoPath,
		"-vf", filter,
		"-vsync", "vfr",
		"-q:v", "3",
		rawPattern,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg scene extract failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	var timestamps []float64
	for _, line := range strings.Split(stderr.String(), "\n") {
		if m := ptsTimeRe.FindStringSubmatch(line); len(m) == 2 {
			if ts, parseErr := strconv.ParseFloat(m[1], 64); parseErr == nil {
				timestamps = append(timestamps, ts)
			}
		}
	}

	rawFiles, _ := filepath.Glob(filepath.Join(slidesDir, "raw_*.jpg"))
	sort.Strings(rawFiles)

	type candidate struct {
		path string
		ts   float64
	}
	var kept []candidate
	for i, f := range rawFiles {
		ts := 0.0
		if i < len(timestamps) {
			ts = timestamps[i]
		}
		if len(kept) > 0 && (ts-kept[len(kept)-1].ts) < minGapSec {
			_ = os.Remove(f)
			continue
		}
		if len(kept) >= maxSlides {
			_ = os.Remove(f)
			continue
		}
		kept = append(kept, candidate{path: f, ts: ts})
	}

	// Fallback for static screencasts (>60s) where scene detector caught <2 frames.
	if len(kept) < 2 && totalDur > 60 {
		for _, c := range kept {
			_ = os.Remove(c.path)
		}
		return extractPeriodicSlides(ctx, videoPath, slidesDir, totalDur, 30.0, maxSlides)
	}

	slides := make([]ExtractedSlide, 0, len(kept))
	for i, c := range kept {
		finalPath := filepath.Join(slidesDir, fmt.Sprintf("slide_%03d.jpg", i+1))
		if err := os.Rename(c.path, finalPath); err != nil {
			return nil, fmt.Errorf("rename slide %d: %w", i+1, err)
		}
		endSec := totalDur
		if i+1 < len(kept) {
			endSec = kept[i+1].ts
		}
		slides = append(slides, ExtractedSlide{
			Index:     i + 1,
			StartSec:  c.ts,
			EndSec:    endSec,
			ImagePath: finalPath,
		})
	}
	return slides, nil
}

func extractPeriodicSlides(ctx context.Context, videoPath, slidesDir string, totalDur, stepSec float64, maxSlides int) ([]ExtractedSlide, error) {
	var slides []ExtractedSlide
	idx := 1
	for ts := 0.0; ts < totalDur && idx <= maxSlides; ts += stepSec {
		outPath := filepath.Join(slidesDir, fmt.Sprintf("slide_%03d.jpg", idx))
		cmd := exec.CommandContext(ctx, "ffmpeg",
			"-y", "-hide_banner", "-loglevel", "error",
			"-ss", fmt.Sprintf("%.2f", ts),
			"-i", videoPath,
			"-frames:v", "1",
			"-q:v", "3",
			outPath,
		)
		if err := cmd.Run(); err != nil {
			break
		}
		endSec := math.Min(ts+stepSec, totalDur)
		slides = append(slides, ExtractedSlide{
			Index:     idx,
			StartSec:  ts,
			EndSec:    endSec,
			ImagePath: outPath,
		})
		idx++
	}
	return slides, nil
}

// SliceAudioChunks extracts 16kHz mono WAV chunks (<= 25s each) covering [startSec, endSec].
func SliceAudioChunks(ctx context.Context, videoPath, audioDir string, startSec, endSec float64) ([]string, error) {
	if endSec <= startSec {
		return nil, nil
	}
	if err := os.MkdirAll(audioDir, 0o750); err != nil {
		return nil, fmt.Errorf("create audio dir: %w", err)
	}
	var chunks []string
	idx := 0
	for cur := startSec; cur < endSec; cur += DefaultChunkSec {
		dur := math.Min(DefaultChunkSec, endSec-cur)
		if dur < 0.25 {
			break
		}
		idx++
		outPath := filepath.Join(audioDir, fmt.Sprintf("chunk_%03d.wav", idx))
		cmd := exec.CommandContext(ctx, "ffmpeg",
			"-y", "-hide_banner", "-loglevel", "error",
			"-ss", fmt.Sprintf("%.3f", cur),
			"-t", fmt.Sprintf("%.3f", dur),
			"-i", videoPath,
			"-vn", "-ar", "16000", "-ac", "1",
			outPath,
		)
		if err := cmd.Run(); err != nil {
			return chunks, fmt.Errorf("ffmpeg slice audio chunk: %w", err)
		}
		chunks = append(chunks, outPath)
	}
	return chunks, nil
}

// BundleJPEGsToPDF writes a valid multi-page PDF-1.4 file (1 page per JPEG slide)
// using pure Go stdlib and DCTDecode passthrough (zero external PDF dependencies).
func BundleJPEGsToPDF(jpegPaths []string, outPDFPath string) error {
	if len(jpegPaths) == 0 {
		return errors.New("no JPEG paths provided for PDF bundling")
	}

	type pageAsset struct {
		jpegBytes []byte
		width     int
		height    int
	}
	assets := make([]pageAsset, 0, len(jpegPaths))
	for _, p := range jpegPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read slide jpeg %s: %w", p, err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("decode jpeg header %s: %w", p, err)
		}
		assets = append(assets, pageAsset{jpegBytes: data, width: cfg.Width, height: cfg.Height})
	}

	// PDF object numbering:
	// 1 = Catalog, 2 = Pages
	// For each page i (0-based):
	//   pageObj = 3 + i*3
	//   imgObj  = 4 + i*3
	//   cntObj  = 5 + i*3
	totalObjs := 2 + len(assets)*3
	offsets := make([]int, totalObjs+1)

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xff\xff\xff\xff\n")

	writeObj := func(objNum int, body []byte) {
		offsets[objNum] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", objNum)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}

	var kids strings.Builder
	for i := range assets {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", 3+i*3)
	}

	writeObj(1, []byte("<< /Type /Catalog /Pages 2 0 R >>"))
	writeObj(2, []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids.String(), len(assets))))

	for i, a := range assets {
		pageObj := 3 + i*3
		imgObj := 4 + i*3
		cntObj := 5 + i*3

		pageDict := fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /Im0 %d 0 R >> >> /MediaBox [0 0 %d %d] /Contents %d 0 R >>",
			imgObj, a.width, a.height, cntObj,
		)
		writeObj(pageObj, []byte(pageDict))

		var imgBuf bytes.Buffer
		fmt.Fprintf(&imgBuf,
			"<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n",
			a.width, a.height, len(a.jpegBytes),
		)
		imgBuf.Write(a.jpegBytes)
		imgBuf.WriteString("\nendstream")
		writeObj(imgObj, imgBuf.Bytes())

		streamCmd := fmt.Sprintf("q\n%d 0 0 %d 0 0 cm\n/Im0 Do\nQ\n", a.width, a.height)
		cntDict := fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(streamCmd), streamCmd)
		writeObj(cntObj, []byte(cntDict))
	}

	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", totalObjs+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= totalObjs; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", totalObjs+1, xrefOffset)

	if err := os.MkdirAll(filepath.Dir(outPDFPath), 0o750); err != nil {
		return err
	}
	return os.WriteFile(outPDFPath, buf.Bytes(), 0o640)
}
