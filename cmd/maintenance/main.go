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

	"flowfeed/internal/media"
	"flowfeed/internal/platform"
	store "flowfeed/internal/storage/mysql"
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
