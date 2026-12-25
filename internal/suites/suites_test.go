package suites

import (
	"testing"
	"unicode/utf8"
)

func TestSuite1LoadsDataset(t *testing.T) {
	s1 := NewSuite1("../../datasets")
	cases, err := s1.Cases()
	if err != nil {
		t.Fatalf("Suite1.Cases: %v", err)
	}
	if len(cases) != 26 {
		t.Fatalf("expected 26 Suite 1 cases, got %d", len(cases))
	}
	for _, c := range cases {
		if c.ID == "" || c.LanguageCode == "" || c.InputText == "" {
			t.Fatalf("invalid case: %+v", c)
		}
		if c.ExpectedStatus == 200 && !c.NeedsSTT {
			t.Fatalf("expected NeedsSTT=true for HTTP 200 case %s", c.ID)
		}
		if c.ExpectedStatus == 400 && c.NeedsSTT {
			t.Fatalf("expected NeedsSTT=false for HTTP 400 case %s", c.ID)
		}
	}
}

func TestSuite5BoundaryCounts(t *testing.T) {
	s5 := NewSuite5()
	cases, err := s5.Cases()
	if err != nil {
		t.Fatalf("Suite5.Cases: %v", err)
	}
	if len(cases) < 28 {
		t.Fatalf("expected at least 28 Suite 5 cases, got %d", len(cases))
	}

	byID := make(map[string]Case, len(cases))
	for _, c := range cases {
		byID[c.ID] = c
	}

	runeChecks := map[string]int{
		"s5_bnd_hi_495r":        495,
		"s5_bnd_hi_500r":        500,
		"s5_bnd_hi_501r":        501,
		"s5_bnd_hi_500r_tagged": 500,
		"s5_bnd_gu_495r":        495,
		"s5_bnd_gu_500r":        500,
		"s5_bnd_gu_501r":        501,
		"s5_bnd_gu_500r_tagged": 500,
		"s5_bnd_ta_500r":        500,
		"s5_bnd_ta_501r":        501,
		"s5_bnd_od_500r":        500,
		"s5_bnd_od_501r":        501,
	}
	for id, want := range runeChecks {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("missing case %s", id)
		}
		got := utf8.RuneCountInString(c.InputText)
		if got != want {
			t.Errorf("%s: got %d runes, want %d", id, got, want)
		}
	}

	for _, id := range []string{"s5_bnd_hi_500b", "s5_bnd_gu_500b"} {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("missing case %s", id)
		}
		if len(c.InputText) > 500 || len(c.InputText) < 490 {
			t.Errorf("%s: expected byte count in [490, 500], got %d", id, len(c.InputText))
		}
	}
}
