package main

import (
	"context"
	"errors"
	"flowfeed/internal/feed"
	"flowfeed/internal/messaging"
	"flowfeed/internal/platform"
	store "flowfeed/internal/storage/mysql"
	"log/slog"
	"os"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("worker", "error", err)
		os.Exit(1)
	}
}
func run() error {
	ctx, stop := platform.Context()
	defer stop()
	metrics := &platform.Metrics{}
	addr := os.Getenv("METRICS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9091"
	}
	if err := platform.StartTelemetry(ctx, addr, metrics); err != nil {
		return err
	}
	c, err := platform.Load()
	if err != nil {
		return err
	}
	db, err := platform.OpenDB(ctx, c)
	if err != nil {
		return err
	}
	defer db.Close()
	rc := platform.Redis(c)
	defer rc.Close()
	repo := store.New(db)
	config := feed.Config{FanoutThreshold: c.FanoutThreshold}
	engine := feed.New(repo, feed.NewRedisCache(rc), config)
	return messaging.RunWorker(ctx, c.RabbitURL, feed.NewProcessor(repo, engine, config), metrics)
}
