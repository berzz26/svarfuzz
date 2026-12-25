package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/berzz26/svarfuzz/backend/internal/config"
	"github.com/berzz26/svarfuzz/backend/internal/ingest"
	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
)

type slideSpec struct {
	bg      string
	fg      string
	accent  string
	title   string
	body1   string
	body2   string
	narration string
}

var raftSlides = []slideSpec{
	{
		bg:        "#ffffff",
		fg:        "#1f1f1f",
		accent:    "#e6651b",
		title:     "1. Raft Consensus Overview",
		body1:     "Roles: Follower  |  Candidate  |  Leader",
		body2:     "Leader sends periodic AppendEntries heartbeats",
		narration: "In Raft consensus, every node starts as a Follower. One elected Leader handles all client writes and sends periodic AppendEntries heartbeats to keep followers synchronized.",
	},
	{
		bg:        "#111827",
		fg:        "#f9fafb",
		accent:    "#ffb053",
		title:     "2. Randomized Election Timeouts",
		body1:     "Timeout range: 150ms to 300ms (per node)",
		body2:     "Prevents repeated split votes during elections",
		narration: "If a follower misses heartbeats past its randomized election timeout between 150 and 300 milliseconds, it becomes a Candidate. Randomization breaks symmetry and prevents split votes.",
	},
	{
		bg:        "#f8fafc",
		fg:        "#0f172a",
		accent:    "#4250d5",
		title:     "3. RequestVote RPC and Log Safety",
		body1:     "Args: term, candidateId, lastLogIndex, lastLogTerm",
		body2:     "Vote granted only if candidate log is up to date",
		narration: "A candidate sends RequestVote RPC containing its term, lastLogIndex, and lastLogTerm. A follower grants its vote only once per term and only if the candidate log is at least as up to date.",
	},
	{
		bg:        "#1f2937",
		fg:        "#ffffff",
		accent:    "#83c040",
		title:     "4. Quorum Majority Safety",
		body1:     "Required votes: floor(N / 2) + 1",
		body2:     "Guarantees at most one Leader per term",
		narration: "To win an election, a candidate must collect a strict majority quorum of N divided by 2 plus 1 votes. Because any two majorities overlap, split brain with two leaders in the same term is impossible.",
	},
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "seed failed: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := storage.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Migrate(ctx); err != nil {
		return err
	}

	client := sarvam.NewClient(cfg.BaseURL, cfg.APIKey, sarvam.DefaultHTTPTimeout)
	tmpDir, err := os.MkdirTemp("", "svarfuzz-seed-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	var segPaths []string
	for i, s := range raftSlides {
		fmt.Printf("[seed] Synthesizing narration for slide %d/4...\n", i+1)
		tts, err := client.SynthesizeTTS(ctx, s.narration, "en-IN", "aparna_en_companion")
		if err != nil || tts.HTTPStatus != 200 || len(tts.AudioBytes) == 0 {
			return fmt.Errorf("tts slide %d failed: status=%d err=%v", i+1, tts.HTTPStatus, err)
		}
		wavPath := filepath.Join(tmpDir, fmt.Sprintf("seg_%d.wav", i+1))
		if err := os.WriteFile(wavPath, tts.AudioBytes, 0o640); err != nil {
			return err
		}

		dur, err := ingest.ProbeDuration(ctx, wavPath)
		if err != nil {
			return err
		}
		segDur := dur + 0.4

		segMP4 := filepath.Join(tmpDir, fmt.Sprintf("seg_%d.mp4", i+1))
		vf := fmt.Sprintf(
			"color=c=%s:s=1280x720:d=%.2f:r=15,drawbox=x=0:y=0:w=1280:h=16:color=%s:t=fill,drawtext=text='%s':x=90:y=170:fontsize=54:fontcolor=%s,drawtext=text='%s':x=90:y=310:fontsize=34:fontcolor=%s,drawtext=text='%s':x=90:y=390:fontsize=30:fontcolor=%s",
			s.bg, segDur, s.accent,
			escapeDrawtext(s.title), s.fg,
			escapeDrawtext(s.body1), s.accent,
			escapeDrawtext(s.body2), s.fg,
		)
		cmd := exec.CommandContext(ctx, "ffmpeg",
			"-y", "-hide_banner", "-loglevel", "error",
			"-f", "lavfi", "-i", vf,
			"-i", wavPath,
			"-c:v", "libx264", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-ar", "16000", "-ac", "1",
			"-shortest",
			segMP4,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("ffmpeg segment %d failed: %w (%s)", i+1, err, string(out))
		}
		segPaths = append(segPaths, segMP4)
	}

	concatList := filepath.Join(tmpDir, "concat.txt")
	var lb strings.Builder
	for _, p := range segPaths {
		fmt.Fprintf(&lb, "file '%s'\n", p)
	}
	if err := os.WriteFile(concatList, []byte(lb.String()), 0o640); err != nil {
		return err
	}

	finalMP4 := filepath.Join(tmpDir, "raft_lecture.mp4")
	concatCmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "concat", "-safe", "0", "-i", concatList,
		"-c", "copy",
		finalMP4,
	)
	if out, err := concatCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg concat failed: %w (%s)", err, string(out))
	}

	fmt.Println("[seed] Ingesting 4-slide lecture end-to-end via Pipeline...")
	pipe := ingest.NewPipeline(client, db, cfg.DataDir)
	lec, err := pipe.Ingest(ctx, ingest.IngestRequest{
		SourceType: "upload",
		LocalPath:  finalMP4,
		Title:      "Raft Consensus & Leader Election",
		Language:   "en-IN",
		MaxSlides:  10,
	}, func(ev ingest.ProgressEvent) {
		fmt.Printf("[%3d%%] %-12s %s\n", ev.Percent, ev.Stage, ev.Message)
	})
	if err != nil {
		return err
	}
	fmt.Printf("[seed] Ready! lecture_id=%s slides=%d dur=%.1fs\n", lec.ID, lec.SlideCount, lec.DurationSec)
	return nil
}

func escapeDrawtext(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}
