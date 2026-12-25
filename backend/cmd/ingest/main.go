package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/berzz26/svarfuzz/backend/internal/config"
	"github.com/berzz26/svarfuzz/backend/internal/ingest"
	"github.com/berzz26/svarfuzz/backend/internal/sarvam"
	"github.com/berzz26/svarfuzz/backend/internal/storage"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "ingest failed: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	ytURL := flag.String("url", "", "YouTube lecture URL")
	localFile := flag.String("file", "", "local .mp4 lecture path")
	title := flag.String("title", "Technical Lecture", "lecture title")
	lang := flag.String("lang", "en-IN", "primary language code (e.g. en-IN, hi-IN)")
	maxSlides := flag.Int("max-slides", ingest.DefaultMaxSlides, "maximum slides to extract")
	flag.Parse()

	if (*ytURL == "" && *localFile == "") || (*ytURL != "" && *localFile != "") {
		return fmt.Errorf("specify exactly one of --url or --file")
	}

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
	pipe := ingest.NewPipeline(client, db, cfg.DataDir)

	req := ingest.IngestRequest{
		SourceType: "upload",
		LocalPath:  *localFile,
		Title:      *title,
		Language:   *lang,
		MaxSlides:  *maxSlides,
	}
	if *ytURL != "" {
		req.SourceType = "youtube"
		req.SourceURL = *ytURL
	}

	lec, err := pipe.Ingest(ctx, req, func(ev ingest.ProgressEvent) {
		fmt.Printf("[%3d%%] %-12s %s\n", ev.Percent, ev.Stage, ev.Message)
	})
	if err != nil {
		return err
	}

	fmt.Println()
	fmt.Printf("Ingested lecture_id=%s | title=%q | slides=%d | dur=%.1fs | status=%s\n",
		lec.ID, lec.Title, lec.SlideCount, lec.DurationSec, lec.Status)
	return nil
}
