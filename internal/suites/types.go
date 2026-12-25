package suites

import (
	"fmt"
	"sort"
	"strings"
)

// Case defines one deterministic test case across any svarfuzz suite.
type Case struct {
	ID             string         `json:"id"`
	Suite          string         `json:"suite"`
	Category       string         `json:"category"`
	LanguageCode   string         `json:"language_code"`
	Speaker        string         `json:"speaker"`
	InputText      string         `json:"input_text"`
	ExpectedText   string         `json:"expected_text"`
	Tags           []string       `json:"tags"`
	ModelRole      string         `json:"model_role"` // "preview" or "baseline"
	Endpoint       string         `json:"endpoint"`   // "rest" or "stream"
	Codec          string         `json:"codec"`
	SampleRate     *int           `json:"sample_rate,omitempty"`
	TakeIndex      int            `json:"take_index"`
	NeedsSTT       bool           `json:"needs_stt"`
	STTMode        string         `json:"stt_mode"`
	ExpectedStatus int            `json:"expected_status"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

// Suite is implemented by every chaos test suite.
type Suite interface {
	Name() string
	Description() string
	Cases() ([]Case, error)
}

// Registry maps suite names to Suite implementations.
type Registry struct {
	suites map[string]Suite
}

// NewRegistry returns an empty suite registry.
func NewRegistry() *Registry {
	return &Registry{suites: make(map[string]Suite)}
}

// NewDefaultRegistry returns a registry pre-populated with all implemented suites.
func NewDefaultRegistry(datasetsDir string) *Registry {
	r := NewRegistry()
	r.Register(NewSuite1(datasetsDir))
	r.Register(NewSuite5())
	return r
}

// Register adds a suite to the registry.
func (r *Registry) Register(s Suite) {
	r.suites[strings.ToLower(s.Name())] = s
}

// Get returns a suite by name.
func (r *Registry) Get(name string) (Suite, bool) {
	s, ok := r.suites[strings.ToLower(strings.TrimSpace(name))]
	return s, ok
}

// List returns all registered suites sorted by name.
func (r *Registry) List() []Suite {
	names := make([]string, 0, len(r.suites))
	for n := range r.suites {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]Suite, 0, len(names))
	for _, n := range names {
		out = append(out, r.suites[n])
	}
	return out
}

// Resolve expands "all" or a comma-separated list of suite names.
func (r *Registry) Resolve(spec string) ([]Suite, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" || spec == "all" {
		return r.List(), nil
	}
	parts := strings.Split(spec, ",")
	seen := make(map[string]bool)
	var out []Suite
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" || seen[name] {
			continue
		}
		s, ok := r.Get(name)
		if !ok {
			return nil, fmt.Errorf("unknown suite %q", name)
		}
		seen[name] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no suites matched %q", spec)
	}
	return out, nil
}
