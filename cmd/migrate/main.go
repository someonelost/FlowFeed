package main

import (
	"flag"
	"flowfeed/internal/platform"
	"log/slog"
	"os"
)

func main() {
	resume := flag.Int64("resume", 0, "explicitly resume one dirty migration after inspection; only replay-safe statements are accepted")
	flag.Parse()
	resumeSet := false
	flag.Visit(func(f *flag.Flag) { resumeSet = resumeSet || f.Name == "resume" })
	if flag.NArg() != 0 || *resume < 0 || (resumeSet && *resume == 0) {
		slog.Error("usage: migrate [-resume positive-version]")
		os.Exit(2)
	}
	ctx, stop := platform.Context()
	defer stop()
	cfg, err := platform.Load()
	if err != nil {
		slog.Error("config", "error", err)
		os.Exit(1)
	}
	db, err := platform.OpenDB(ctx, cfg)
	if err != nil {
		slog.Error("database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	if err = platform.MigrateWithOptions(ctx, db, platform.MigrationOptions{ResumeVersion: *resume}); err != nil {
		slog.Error("migration", "error", err)
		os.Exit(1)
	}
	slog.Info("migrations applied")
}
