package scoring

import (
	"math"
	"reflect"
	"testing"
)

func TestNormalizeAndIndicWER_CER(t *testing.T) {
	// Devanagari exact match with punctuation difference
	hiExp := "नमस्ते, आपका दिन शुभ हो!"
	hiAct := "नमस्ते आपका दिन शुभ हो"
	if got := WER(hiExp, hiAct); got != 0 {
		t.Fatalf("expected Hindi WER=0, got %.4f", got)
	}
	if got := CER(hiExp, hiAct); got != 0 {
		t.Fatalf("expected Hindi CER=0, got %.4f", got)
	}

	// Gujarati single-rune substitution: WER is higher than rune-based CER.
	guExp := "અમદાવાદ શહેર"
	guAct := "અમદાવાદ શહર"
	wer := WER(guExp, guAct)
	cer := CER(guExp, guAct)
	if wer != 0.5 {
		t.Fatalf("expected Gujarati WER=0.5, got %.4f", wer)
	}
	if cer <= 0 || cer >= 0.2 {
		t.Fatalf("expected small rune-based Gujarati CER in (0, 0.2), got %.4f", cer)
	}
}

func TestDetectTagLeak(t *testing.T) {
	// Positive: spoken malformed tag tokens
	leaked, terms := DetectTagLeak("Wait did you say that", "Wait slash laugh did you say that")
	if !leaked {
		t.Fatalf("expected tag leak detection")
	}
	want := []string{"laugh", "slash"}
	if !reflect.DeepEqual(terms, want) {
		t.Fatalf("got terms=%v want %v", terms, want)
	}

	leaked, terms = DetectTagLeak("Stop talking", "angery stop talking")
	if !leaked || !reflect.DeepEqual(terms, []string{"angery"}) {
		t.Fatalf("expected angery leak, got leaked=%v terms=%v", leaked, terms)
	}

	// Positive: spoken HTML/SSML markup phrases
	leaked, terms = DetectTagLeak("This message is very important today.", "This message is less than B, greater than very less than by B greater than important today.")
	if !leaked {
		t.Fatalf("expected HTML markup leak detection")
	}
	wantHTML := []string{"greater than", "less than"}
	if !reflect.DeepEqual(terms, wantHTML) {
		t.Fatalf("got terms=%v want %v", terms, wantHTML)
	}

	// Negative: legitimate word in expectedText must not false-positive
	leaked, terms = DetectTagLeak("I am happy today", "I am happy today.")
	if leaked || len(terms) != 0 {
		t.Fatalf("unexpected false positive: leaked=%v terms=%v", leaked, terms)
	}
}

func TestFlakeStats(t *testing.T) {
	vals := []float64{2, 4, 4, 4, 5, 5, 7, 9}
	if m := Mean(vals); math.Abs(m-5.0) > 1e-9 {
		t.Fatalf("expected mean=5.0, got %f", m)
	}
	if sd := StdDev(vals); math.Abs(sd-2.0) > 1e-9 {
		t.Fatalf("expected stddev=2.0, got %f", sd)
	}
	if cv := CoeffOfVariation(vals); math.Abs(cv-0.4) > 1e-9 {
		t.Fatalf("expected cv=0.4, got %f", cv)
	}
}
