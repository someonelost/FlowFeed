package main

import (
	"flowfeed/internal/platform"
	"log/slog"
	"os"
)

func main() {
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
	if err = platform.Migrate(ctx, db); err != nil {
		slog.Error("migration", "error", err)
		os.Exit(1)
	}
	slog.Info("migrations applied")
}
