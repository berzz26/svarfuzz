package web

import (
	"strings"
	"testing"

	"github.com/berzz26/svarfuzz/internal/storage"
)

func TestComputeFadeDriftDB(t *testing.T) {
	ws := []storage.AudioWindow{
		{WindowIndex: 0, StartMS: 0, EndMS: 500, MeanDB: -30},
		{WindowIndex: 1, StartMS: 500, EndMS: 1000, MeanDB: -28},
		{WindowIndex: 2, StartMS: 1000, EndMS: 1500, MeanDB: -24},
		{WindowIndex: 3, StartMS: 1500, EndMS: 2000, MeanDB: -20},
		{WindowIndex: 4, StartMS: 2000, EndMS: 2500, MeanDB: -18},
		{WindowIndex: 5, StartMS: 2500, EndMS: 3000, MeanDB: -16},
	}
	drift, ok := ComputeFadeDriftDB(ws)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	// first third avg = -29, last third avg = -17 -> drift = +12 dB
	if drift < 11.9 || drift > 12.1 {
		t.Fatalf("expected drift ~12.0 dB, got %.2f", drift)
	}
}

func TestBuildLoudnessSVG(t *testing.T) {
	ws := []storage.AudioWindow{
		{WindowIndex: 0, StartMS: 0, EndMS: 500, MeanDB: -22.5, MaxDB: -3.2},
		{WindowIndex: 1, StartMS: 500, EndMS: 1000, MeanDB: -14.1, MaxDB: -0.1},
	}
	svg := string(BuildLoudnessSVG(ws, 420, 110))
	for _, want := range []string{"<svg", "<polyline", "<circle", "dBFS"} {
		if !strings.Contains(svg, want) {
			t.Errorf("expected SVG to contain %q", want)
		}
	}

	empty := string(BuildLoudnessSVG(nil, 420, 110))
	if !strings.Contains(empty, "No audio window data") {
		t.Errorf("expected empty SVG placeholder, got %s", empty)
	}
}

func TestBuildSanitizedCurl(t *testing.T) {
	r := storage.ResultWithCase{
		EvalResult: storage.EvalResult{
			ModelRole:    "preview",
			Endpoint:     "rest",
			DecodedCodec: "pcm_s16le",
		},
		LanguageCode: "en-IN",
		Speaker:      "aparna_en_companion",
		InputText:    "<happy> It's great!",
	}
	cmd := BuildSanitizedCurl(r)
	if !strings.Contains(cmd, "$SARVAM_API_KEY") {
		t.Errorf("expected $SARVAM_API_KEY in curl command")
	}
	if !strings.Contains(cmd, "$SARVAM_TTS_MODEL") {
		t.Errorf("expected $SARVAM_TTS_MODEL in curl command")
	}
	if !strings.Contains(cmd, `"output_audio_codec": "wav"`) {
		t.Errorf("expected wav codec normalization in curl command: %s", cmd)
	}
}
