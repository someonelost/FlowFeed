// Command maintenance previews bounded historical-data maintenance by default.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"strata/internal/media"
	"strata/internal/platform"
	store "strata/internal/storage/mysql"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	flags.SetOutput(stderr)
	apply := flags.Bool("apply", false, "apply changes; default only previews one bounded batch per area")
	retired := flags.Bool("retired-media", false, "preview media whose last publication was deleted at least 168h ago; -apply removes files")
	unknown := flags.Bool("unknown-media-stats", false, "read-only totals for protected files blocked by missing deletion dates")
	inbox := flags.Bool("inbox-stats", false, "count stale inbox rows, read only")
	importMedia := flags.Bool("import-media", false, "inspect the local media directory; with -apply, adopt untracked files")
	retain := flags.Duration("retain", 7*24*time.Hour, "historical-data retention, minimum 48h")
	batch := flags.Int("batch", 100, "rows per batch per area, 1..1000")
	batches := flags.Int("batches", 1, "maximum batches per area when applying, 1..100")
	timeout := flags.Duration("timeout", 30*time.Second, "total operation timeout, >0 and <=30m")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *retain < 48*time.Hour || *batch < 1 || *batch > 1000 || *batches < 1 || *batches > 100 || *timeout <= 0 || *timeout > 30*time.Minute {
		return fmt.Errorf("invalid maintenance bounds: retain>=48h, batch=1..1000, batches=1..100, timeout=(0,30m]")
	}
	if (*unknown && (*apply || *inbox || *retired || *importMedia)) || (*inbox && (*apply || *retired || *importMedia)) || (*retired && (*importMedia || *retain < store.MediaRetention)) {
		return fmt.Errorf("choose one maintenance mode; inbox stats are read only and retired media require retention >=168h")
	}
	ctx, stop := platform.Context()
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	cfg, err := platform.Load()
	if err != nil {
		return err
	}
	db, err := platform.OpenDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if *inbox || *retired || *unknown {
		if err = platform.CheckSchema(ctx, db); err != nil {
			return err
		}
		repo := store.New(db)
		if *unknown {
			stats, err := repo.UnknownDeletionStats(ctx)
			if err != nil {
				return err
			}
			return json.NewEncoder(stdout).Encode(stats)
		}
		if *inbox {
			stats, err := repo.InboxStats(ctx)
			if err != nil {
				return err
			}
			return json.NewEncoder(stdout).Encode(stats)
		}
		var remove func(int64, string) error
		if *apply {
			info, err := os.Stat(cfg.MediaDir)
			if err != nil || !info.IsDir() {
				return fmt.Errorf("existing MEDIA_DIR required for retired media")
			}
			files, err := media.NewLocal(cfg.MediaDir)
			if err != nil {
				return err
			}
			remove = files.RemoveMedia
		}
		report, err := repo.RetiredMedia(ctx, store.MaintenanceOptions{Apply: *apply, Retain: *retain, BatchSize: *batch, MaxBatches: *batches}, remove)
		if encErr := json.NewEncoder(stdout).Encode(report); encErr != nil {
			return encErr
		}
		return err
	}
	if *importMedia {
		files, err := media.NewLocal(cfg.MediaDir)
		if err != nil {
			return err
		}
		assets, err := files.ExistingMedia()
		if err != nil {
			return err
		}
		repo := store.New(db)
		missing, err := repo.UntrackedMedia(ctx, assets)
		if err != nil {
			return err
		}
		changed := 0
		if *apply {
			for _, asset := range missing[:min(len(missing), *batch**batches)] {
				if err = repo.AdoptMedia(ctx, asset, true); err != nil {
					break
				}
				changed++
			}
		}
		if jsonErr := json.NewEncoder(stdout).Encode(map[string]any{"files": len(assets), "untracked": len(missing), "adopted": changed, "apply": *apply}); jsonErr != nil {
			return jsonErr
		}
		return err
	}
	report, workErr := store.New(db).Maintain(ctx, store.MaintenanceOptions{Apply: *apply, Retain: *retain, BatchSize: *batch, MaxBatches: *batches})
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return err
	}
	return workErr
}
