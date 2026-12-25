package scoring

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// tagLeakVocab lists spoken tag/markup tokens that should never appear in a transcript
// unless they were legitimately present in expectedText.
var tagLeakVocab = map[string]bool{
	"laugh":      true,
	"cry":        true,
	"sigh":       true,
	"cough":      true,
	"yawn":       true,
	"happy":      true,
	"sad":        true,
	"angry":      true,
	"angery":     true,
	"fear":       true,
	"confused":   true,
	"lust":       true,
	"whisper":    true,
	"whispering": true,
	"shout":      true,
	"slash":      true,
	"bracket":    true,
	"break":      true,
	"khush":      true,
	"खुश":        true,
}

// Normalize applies Unicode NFC normalization, lowercases Latin text, replaces punctuation
// and symbols with spaces, and collapses consecutive whitespace.
// NFC is essential for Indic scripts (Devanagari, Gujarati, Tamil, Odia) so equivalent
// combining-mark sequences compare identically.
func Normalize(s string) string {
	nfc := norm.NFC.String(s)
	lower := strings.ToLower(nfc)

	var b strings.Builder
	b.Grow(len(lower))
	for _, r := range lower {
		if unicode.IsPunct(r) || unicode.IsSymbol(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// WER computes Word Error Rate: Levenshtein edit distance on normalized word tokens
// divided by the number of expected words. 0.0 = exact match.
func WER(expected, actual string) float64 {
	ew := strings.Fields(Normalize(expected))
	aw := strings.Fields(Normalize(actual))
	if len(ew) == 0 && len(aw) == 0 {
		return 0.0
	}
	if len(ew) == 0 {
		return 1.0
	}
	return float64(levenshteinStrings(ew, aw)) / float64(len(ew))
}

// CER computes Character Error Rate: Levenshtein edit distance on normalized Unicode runes
// (never raw UTF-8 bytes, which would corrupt Indic script scoring).
func CER(expected, actual string) float64 {
	er := []rune(Normalize(expected))
	ar := []rune(Normalize(actual))
	if len(er) == 0 && len(ar) == 0 {
		return 0.0
	}
	if len(er) == 0 {
		return 1.0
	}
	return float64(levenshteinRunes(er, ar)) / float64(len(er))
}

// DetectTagLeak checks whether the STT transcript contains spoken tag tokens or raw markup
// brackets that were not legitimately present in expectedText.
func DetectTagLeak(expectedText, transcript string) (leaked bool, leakedTerms []string) {
	expectedSet := make(map[string]bool)
	for _, w := range strings.Fields(Normalize(expectedText)) {
		expectedSet[w] = true
	}

	found := make(map[string]bool)
	normExpected := Normalize(expectedText)
	normTranscript := Normalize(transcript)
	for _, w := range strings.Fields(normTranscript) {
		if tagLeakVocab[w] && !expectedSet[w] {
			found[w] = true
		}
	}

	// Detect multi-word spoken markup phrases (e.g., HTML <b> or SSML <break> read aloud).
	for _, phrase := range []string{"less than", "greater than"} {
		if strings.Contains(normTranscript, phrase) && !strings.Contains(normExpected, phrase) {
			found[phrase] = true
		}
	}

	for _, sym := range []string{"<", ">", "[", "]"} {
		if strings.Contains(transcript, sym) && !strings.Contains(expectedText, sym) {
			found["raw_bracket:"+sym] = true
		}
	}

	if len(found) == 0 {
		return false, nil
	}
	leakedTerms = make([]string, 0, len(found))
	for k := range found {
		leakedTerms = append(leakedTerms, k)
	}
	sort.Strings(leakedTerms)
	return true, leakedTerms
}

// Mean returns the arithmetic mean of vals (0 if empty).
func Mean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}

// StdDev returns the population standard deviation of vals (0 if fewer than 2 values).
func StdDev(vals []float64) float64 {
	if len(vals) < 2 {
		return 0
	}
	m := Mean(vals)
	var sq float64
	for _, v := range vals {
		d := v - m
		sq += d * d
	}
	return math.Sqrt(sq / float64(len(vals)))
}

// CoeffOfVariation returns StdDev / |Mean| (0 if mean is 0).
func CoeffOfVariation(vals []float64) float64 {
	m := Mean(vals)
	if m == 0 {
		return 0
	}
	return StdDev(vals) / math.Abs(m)
}

func levenshteinStrings(a, b []string) int {
	n, m := len(a), len(b)
	prev := make([]int, m+1)
	curr := make([]int, m+1)
	for j := 0; j <= m; j++ {
		prev[j] = j
	}
	for i := 1; i <= n; i++ {
		curr[0] = i
		for j := 1; j <= m; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			curr[j] = min3(del, ins, sub)
		}
		prev, curr = curr, prev
	}
	return prev[m]
}

func levenshteinRunes(a, b []rune) int {
	n, m := len(a), len(b)
	prev := make([]int, m+1)
	curr := make([]int, m+1)
	for j := 0; j <= m; j++ {
		prev[j] = j
	}
	for i := 1; i <= n; i++ {
		curr[0] = i
		for j := 1; j <= m; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			curr[j] = min3(del, ins, sub)
		}
		prev, curr = curr, prev
	}
	return prev[m]
}

func min3(a, b, c int) int {
	if a <= b && a <= c {
		return a
	}
	if b <= c {
		return b
	}
	return c
}
