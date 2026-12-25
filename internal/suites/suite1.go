package suites

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Suite1 tests valid emotion/sound tags and malformed mutations for tag leakage and silent rewrites.
type Suite1 struct {
	datasetsDir string
}

// NewSuite1 constructs Suite 1 reading datasets/suite1_tags.jsonl.
func NewSuite1(datasetsDir string) *Suite1 {
	if datasetsDir == "" {
		datasetsDir = "datasets"
	}
	return &Suite1{datasetsDir: datasetsDir}
}

func (s *Suite1) Name() string { return "suite1" }

func (s *Suite1) Description() string {
	return "Tag Leakage & Silent Rewrite Hunter (12 valid tags + malformed mutations with saaras:v4 verbatim STT)"
}

func (s *Suite1) Cases() ([]Case, error) {
	path := filepath.Join(s.datasetsDir, "suite1_tags.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open suite1 dataset %s: %w", path, err)
	}
	defer f.Close()

	var cases []Case
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var c Case
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("parse suite1 line %d: %w", lineNo, err)
		}
		if c.Suite == "" {
			c.Suite = s.Name()
		}
		if c.ModelRole == "" {
			c.ModelRole = "preview"
		}
		if c.Endpoint == "" {
			c.Endpoint = "rest"
		}
		if c.Codec == "" {
			c.Codec = "wav"
		}
		if c.ExpectedStatus == 0 {
			c.ExpectedStatus = 200
		}
		c.NeedsSTT = c.ExpectedStatus == 200
		c.STTMode = "verbatim"
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read suite1 dataset: %w", err)
	}
	return cases, nil
}
