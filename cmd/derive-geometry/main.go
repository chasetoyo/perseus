// Command derive-geometry fills gaps in the track catalog from uploaded laps.
//
// Deliberately a command rather than a background job. It rewrites curated
// data, so somebody should decide when it runs and read what it did — and
// --dry-run means that decision can be made from the output rather than from
// this comment.
//
//	go run ./cmd/derive-geometry --dry-run
//	go run ./cmd/derive-geometry --config <uuid>
//	go run ./cmd/derive-geometry --apply
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/config"
	"perseus/internal/db"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// maxLapsPerConfig bounds both memory and the influence of one busy weekend.
// A hundred laps is far past the point where another one moves the median.
const maxLapsPerConfig = 100

func main() {
	var (
		apply    = flag.Bool("apply", false, "write the results; without it nothing is saved")
		dryRun   = flag.Bool("dry-run", false, "explicitly report only (the default behaviour)")
		configID = flag.String("config", "", "restrict to one track config UUID")
		timeout  = flag.Duration("timeout", 30*time.Minute, "overall time limit")
	)
	flag.Parse()

	logger, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	defer logger.Sync() //nolint:errcheck

	if *apply && *dryRun {
		logger.Fatal("--apply and --dry-run contradict each other")
	}

	cfg, err := config.Load()
	if err != nil {
		logger.Fatal("failed to load config", zap.Error(err))
	}
	database := db.New(*cfg, logger)
	defer database.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	repo := repository.NewGeometryRepository(database, logger)

	candidates, err := repo.DerivableConfigs(ctx)
	if err != nil {
		logger.Fatal("failed to list candidates", zap.Error(err))
	}

	if *configID != "" {
		id, err := uuid.Parse(*configID)
		if err != nil {
			logger.Fatal("--config is not a UUID", zap.String("value", *configID))
		}
		filtered := candidates[:0]
		for _, c := range candidates {
			if c.ID == id {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}

	fmt.Printf("%d config(s) eligible%s\n\n", len(candidates), map[bool]string{
		true:  "",
		false: "  (nothing written — pass --apply)",
	}[*apply])

	var written, skipped int
	for _, candidate := range candidates {
		name := fmt.Sprintf("%s / %s", candidate.TrackName, candidate.ConfigName)

		laps, err := repo.LapPaths(ctx, candidate.ID, maxLapsPerConfig)
		if err != nil {
			logger.Error("failed to load laps", zap.String("config", name), zap.Error(err))
			skipped++
			continue
		}

		geometry := service.DeriveGeometry(laps)
		if geometry == nil {
			// The common outcome, and not a failure: most configs have not
			// been driven enough yet.
			fmt.Printf("  skip  %-52s %d lap(s), not enough agreement\n", trim(name, 52), len(laps))
			skipped++
			continue
		}

		fmt.Printf("  ok    %-52s %2d laps  %6.0fm  %2d corners  spread %.2f%%%s\n",
			trim(name, 52), geometry.LapsUsed, geometry.LengthM, len(geometry.Corners),
			geometry.SpreadPct, needs(candidate))

		if !*apply {
			continue
		}
		if err := repo.SaveDerived(ctx, candidate.ID, geometry); err != nil {
			logger.Error("failed to save", zap.String("config", name), zap.Error(err))
			skipped++
			continue
		}
		written++
	}

	fmt.Printf("\n%d written, %d skipped\n", written, skipped)
	if !*apply && len(candidates) > 0 {
		fmt.Println("re-run with --apply to save")
	}
	os.Exit(0)
}

func needs(c repository.DerivableConfig) string {
	out := "  fills:"
	if c.NeedsLength {
		out += " length"
	}
	if c.NeedsDrivingLine {
		out += " line"
	}
	if c.NeedsCorners {
		out += " corners"
	}
	return out
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
