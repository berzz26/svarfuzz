package suites

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Suite5 tests 500-char Indic rune vs UTF-8 byte boundaries, omitted-speaker fallback,
// and codec/sample-rate decode integrity via ffprobe (no STT calls needed).
type Suite5 struct{}

// NewSuite5 constructs Suite 5.
func NewSuite5() *Suite5 { return &Suite5{} }

func (s *Suite5) Name() string { return "suite5" }

func (s *Suite5) Description() string {
	return "500-Char Indic Boundary, Speaker Fallback & Codec Torture (ffprobe decode verified)"
}

func (s *Suite5) Cases() ([]Case, error) {
	var cases []Case

	// 1. Indic 500-char boundary tests (14 cases)
	hiPhrase := "नमस्ते भारत। "
	guPhrase := "નમસ્તે ગુજરાત। "
	taPhrase := "வணக்கம் தமிழ்। "
	odPhrase := "ନମସ୍କାର ଓଡ଼ିଶା। "

	addBoundary := func(id, lang, speaker, text string, expectedStatus int, kind string) {
		cases = append(cases, Case{
			ID:             id,
			Suite:          s.Name(),
			Category:       "indic_boundary",
			LanguageCode:   lang,
			Speaker:        speaker,
			InputText:      text,
			ExpectedText:   "",
			ModelRole:      "preview",
			Endpoint:       "rest",
			Codec:          "wav",
			NeedsSTT:       false,
			ExpectedStatus: expectedStatus,
			Metadata: map[string]any{
				"boundary_kind": kind,
				"rune_count":    utf8.RuneCountInString(text),
				"byte_count":    len(text),
			},
		})
	}

	// Hindi: 495, 500, 501 runes, 500 runes with <happy> tag, ~500 UTF-8 bytes
	addBoundary("s5_bnd_hi_495r", "hi-IN", "ashok_hi_news", buildExactRuneText(hiPhrase, 495), 200, "495_runes")
	addBoundary("s5_bnd_hi_500r", "hi-IN", "ashok_hi_news", buildExactRuneText(hiPhrase, 500), 200, "500_runes")
	addBoundary("s5_bnd_hi_501r", "hi-IN", "ashok_hi_news", buildExactRuneText(hiPhrase, 501), 400, "501_runes")
	addBoundary("s5_bnd_hi_500r_tagged", "hi-IN", "ashok_hi_news", buildTaggedExactRuneText("<happy> ", hiPhrase, 500), 200, "500_runes_tagged")
	addBoundary("s5_bnd_hi_500b", "hi-IN", "ashok_hi_news", buildExactByteText(hiPhrase, 500), 200, "500_bytes")

	// Gujarati: 495, 500, 501 runes, 500 runes with <happy> tag, ~500 UTF-8 bytes
	addBoundary("s5_bnd_gu_495r", "gu-IN", "ishita_enhi_customer_expressive", buildExactRuneText(guPhrase, 495), 200, "495_runes")
	addBoundary("s5_bnd_gu_500r", "gu-IN", "ishita_enhi_customer_expressive", buildExactRuneText(guPhrase, 500), 200, "500_runes")
	addBoundary("s5_bnd_gu_501r", "gu-IN", "ishita_enhi_customer_expressive", buildExactRuneText(guPhrase, 501), 400, "501_runes")
	addBoundary("s5_bnd_gu_500r_tagged", "gu-IN", "ishita_enhi_customer_expressive", buildTaggedExactRuneText("<happy> ", guPhrase, 500), 200, "500_runes_tagged")
	addBoundary("s5_bnd_gu_500b", "gu-IN", "ishita_enhi_customer_expressive", buildExactByteText(guPhrase, 500), 200, "500_bytes")

	// Tamil & Odia: 500 and 501 runes
	addBoundary("s5_bnd_ta_500r", "ta-IN", "gokul_ta_narration", buildExactRuneText(taPhrase, 500), 200, "500_runes")
	addBoundary("s5_bnd_ta_501r", "ta-IN", "gokul_ta_narration", buildExactRuneText(taPhrase, 501), 400, "501_runes")
	addBoundary("s5_bnd_od_500r", "od-IN", "aparna_en_companion", buildExactRuneText(odPhrase, 500), 200, "500_runes")
	addBoundary("s5_bnd_od_501r", "od-IN", "aparna_en_companion", buildExactRuneText(odPhrase, 501), 400, "501_runes")

	// 2. Omitted speaker fallback tests (2 cases)
	cases = append(cases,
		Case{
			ID:             "s5_fallback_hi_nospeaker",
			Suite:          s.Name(),
			Category:       "speaker_fallback",
			LanguageCode:   "hi-IN",
			Speaker:        "",
			InputText:      "नमस्ते, यह स्पीकर फॉलबैक परीक्षण है।",
			ModelRole:      "preview",
			Endpoint:       "rest",
			Codec:          "wav",
			ExpectedStatus: 200,
			Metadata:       map[string]any{"note": "omitted speaker expected to fall back to default English voice"},
		},
		Case{
			ID:             "s5_fallback_gu_nospeaker",
			Suite:          s.Name(),
			Category:       "speaker_fallback",
			LanguageCode:   "gu-IN",
			Speaker:        "",
			InputText:      "નમસ્તે, આ સ્પીકર ફોલબેક પરીક્ષણ છે.",
			ModelRole:      "preview",
			Endpoint:       "rest",
			Codec:          "wav",
			ExpectedStatus: 200,
			Metadata:       map[string]any{"note": "omitted speaker expected to fall back to default English voice"},
		},
	)

	// 3. Codec & sample-rate torture matrix (12 cases)
	const codecText = "Codec verification test for audio pipeline integrity."
	defaultCodecs := []struct {
		codec          string
		expectedStatus int
	}{
		{"wav", 200},
		{"mp3", 200},
		{"aac", 200},
		{"flac", 200},
		{"linear16", 200},
		{"mulaw", 200},
		{"alaw", 200},
		{"opus", 400}, // opus requires non-default sample rate
	}
	for _, cc := range defaultCodecs {
		cases = append(cases, Case{
			ID:             "s5_codec_" + cc.codec + "_default",
			Suite:          s.Name(),
			Category:       "codec_matrix",
			LanguageCode:   "en-IN",
			Speaker:        "aparna_en_companion",
			InputText:      codecText,
			ModelRole:      "preview",
			Endpoint:       "rest",
			Codec:          cc.codec,
			ExpectedStatus: cc.expectedStatus,
		})
	}

	// Opus with explicit 24000 Hz (expected 200)
	sr24k := 24000
	cases = append(cases, Case{
		ID:             "s5_codec_opus_24000",
		Suite:          s.Name(),
		Category:       "codec_matrix",
		LanguageCode:   "en-IN",
		Speaker:        "aparna_en_companion",
		InputText:      codecText,
		ModelRole:      "preview",
		Endpoint:       "rest",
		Codec:          "opus",
		SampleRate:     &sr24k,
		ExpectedStatus: 200,
	})

	// REST-only high sample rates on WAV
	for _, rate := range []int{32000, 44100, 48000} {
		r := rate
		cases = append(cases, Case{
			ID:             fmt.Sprintf("s5_codec_wav_%d", rate),
			Suite:          s.Name(),
			Category:       "codec_matrix",
			LanguageCode:   "en-IN",
			Speaker:        "aparna_en_companion",
			InputText:      codecText,
			ModelRole:      "preview",
			Endpoint:       "rest",
			Codec:          "wav",
			SampleRate:     &r,
			ExpectedStatus: 200,
		})
	}

	return cases, nil
}

func buildExactRuneText(basePhrase string, targetRunes int) string {
	phraseRunes := []rune(basePhrase)
	if len(phraseRunes) == 0 || targetRunes <= 0 {
		return ""
	}
	var out []rune
	for len(out) < targetRunes {
		rem := targetRunes - len(out)
		if rem >= len(phraseRunes) {
			out = append(out, phraseRunes...)
		} else {
			out = append(out, phraseRunes[:rem]...)
		}
	}
	return string(out)
}

func buildTaggedExactRuneText(prefix, basePhrase string, totalRunes int) string {
	prefixRunes := utf8.RuneCountInString(prefix)
	if prefixRunes >= totalRunes {
		return string([]rune(prefix)[:totalRunes])
	}
	return prefix + buildExactRuneText(basePhrase, totalRunes-prefixRunes)
}

func buildExactByteText(basePhrase string, maxBytes int) string {
	var b strings.Builder
	for _, r := range strings.Repeat(basePhrase, (maxBytes/len(basePhrase))+2) {
		if b.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
