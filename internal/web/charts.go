package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/berzz26/svarfuzz/internal/audio"
	"github.com/berzz26/svarfuzz/internal/config"
	"github.com/berzz26/svarfuzz/internal/storage"
)

const (
	svgMinDB = -50.0
	svgMaxDB = 0.0
)

// ComputeFadeDriftDB calculates loudness drift (in dB) from the first third of windows
// to the final third. Positive drift on <whisper> means volume crept upward over time.
func ComputeFadeDriftDB(windows []storage.AudioWindow) (driftDB float64, ok bool) {
	if len(windows) < 3 {
		return 0, false
	}
	third := len(windows) / 3
	if third < 1 {
		third = 1
	}
	var firstSum, lastSum float64
	for i := 0; i < third; i++ {
		firstSum += windows[i].MeanDB
		lastSum += windows[len(windows)-1-i].MeanDB
	}
	firstAvg := firstSum / float64(third)
	lastAvg := lastSum / float64(third)
	return lastAvg - firstAvg, true
}

// BuildLoudnessSVG renders a crisp inline SVG curve of windowed mean_db and clipping peaks.
// All numeric attributes are formatted with %.1f; no untrusted strings are interpolated.
func BuildLoudnessSVG(windows []storage.AudioWindow, width, height int) template.HTML {
	if width <= 0 {
		width = 420
	}
	if height <= 0 {
		height = 110
	}
	if len(windows) == 0 {
		return template.HTML(fmt.Sprintf(
			`<svg class="db-chart" viewBox="0 0 %d %d" role="img" aria-label="No audio window data">`+
				`<rect x="0" y="0" width="%d" height="%d" rx="6" fill="#0f172a"/>`+
				`<text x="%d" y="%d" fill="#64748b" font-size="11" text-anchor="middle">No audio window data</text></svg>`,
			width, height, width, height, width/2, height/2+4,
		))
	}

	padLeft := 36.0
	padRight := 10.0
	padTop := 10.0
	padBottom := 20.0
	plotW := float64(width) - padLeft - padRight
	plotH := float64(height) - padTop - padBottom

	dbToY := func(db float64) float64 {
		if math.IsNaN(db) || math.IsInf(db, 0) || db < svgMinDB {
			db = svgMinDB
		}
		if db > svgMaxDB {
			db = svgMaxDB
		}
		ratio := (db - svgMinDB) / (svgMaxDB - svgMinDB)
		return padTop + (1.0-ratio)*plotH
	}

	xForIdx := func(i int) float64 {
		if len(windows) == 1 {
			return padLeft + plotW/2
		}
		return padLeft + (float64(i)/float64(len(windows)-1))*plotW
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="db-chart" viewBox="0 0 %d %d" role="img" aria-label="Windowed loudness curve in dBFS">`, width, height)
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" rx="6" fill="#0f172a" stroke="#1e293b" stroke-width="1"/>`, width, height)

	// Gridlines at 0, -15, -30, -45 dBFS
	for _, db := range []float64{0, -15, -30, -45} {
		y := dbToY(db)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#1e293b" stroke-dasharray="3,3" stroke-width="1"/>`,
			padLeft, y, padLeft+plotW, y)
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="#64748b" font-size="9" text-anchor="end">%.0f</text>`,
			padLeft-4, y+3, db)
	}

	// Red dashed clipping threshold line at -0.2 dBFS
	clipY := dbToY(audio.ClippingThresholdDB)
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#ef4444" stroke-dasharray="4,3" stroke-width="1" opacity="0.7"/>`,
		padLeft, clipY, padLeft+plotW, clipY)

	// Area fill + mean_db polyline
	var linePts strings.Builder
	var areaPts strings.Builder
	baseY := padTop + plotH
	fmt.Fprintf(&areaPts, "%.1f,%.1f ", xForIdx(0), baseY)
	for i, w := range windows {
		x := xForIdx(i)
		y := dbToY(w.MeanDB)
		if i > 0 {
			linePts.WriteByte(' ')
		}
		fmt.Fprintf(&linePts, "%.1f,%.1f", x, y)
		fmt.Fprintf(&areaPts, "%.1f,%.1f ", x, y)
	}
	fmt.Fprintf(&areaPts, "%.1f,%.1f", xForIdx(len(windows)-1), baseY)

	fmt.Fprintf(&b, `<polygon points="%s" fill="#38bdf8" fill-opacity="0.18"/>`, areaPts.String())
	fmt.Fprintf(&b, `<polyline points="%s" fill="none" stroke="#38bdf8" stroke-width="1.8" stroke-linejoin="round"/>`, linePts.String())

	// Peak clipping markers
	for i, w := range windows {
		if w.MaxDB >= audio.ClippingThresholdDB {
			x := xForIdx(i)
			y := dbToY(w.MaxDB)
			fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="2.6" fill="#f87171"/>`, x, y)
		}
	}

	// Time axis labels
	totalSec := float64(windows[len(windows)-1].EndMS) / 1000.0
	fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="#64748b" font-size="9">0s</text>`, padLeft, float64(height)-5)
	fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="#64748b" font-size="9" text-anchor="end">%.1fs (dBFS)</text>`, padLeft+plotW, float64(height)-5, totalSec)

	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// BuildSanitizedCurl builds a copy-pasteable curl reproducer with credentials and
// embargoed model IDs strictly replaced by $SARVAM_API_KEY and $SARVAM_TTS_MODEL.
func BuildSanitizedCurl(r storage.ResultWithCase) string {
	endpoint := "https://api.sarvam.ai/text-to-speech"
	if r.Endpoint == "stream" {
		endpoint = "https://api.sarvam.ai/text-to-speech/stream"
	}

	modelVar := "$SARVAM_TTS_MODEL"
	if r.ModelRole == "baseline" {
		modelVar = config.DefaultBaselineTTS
	}

	codec := r.DecodedCodec
	if codec == "pcm_s16le" || codec == "" {
		codec = "wav"
	}

	payload := map[string]any{
		"model":              modelVar,
		"text":               r.InputText,
		"language_code":      r.LanguageCode,
		"output_audio_codec": codec,
	}
	if r.Speaker != "" {
		payload["speaker"] = r.Speaker
	}
	jsonBytes, _ := json.MarshalIndent(payload, "", "  ")
	escapedJSON := strings.ReplaceAll(string(jsonBytes), `'`, `'\''`)

	return fmt.Sprintf(
		"curl -X POST %s \\\n  --max-time 90 \\\n  -H \"api-subscription-key: $SARVAM_API_KEY\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '%s'",
		endpoint, escapedJSON,
	)
}
