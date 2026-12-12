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
		slog.Error("consumer", "error", err)
		os.Exit(1)
	}
}
func run() error {
	ctx, stop := platform.Context()
	defer stop()
	c, err := platform.Load()
	if err != nil {
		return err
	}
	metrics := &platform.Metrics{}
	addr := os.Getenv("METRICS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9094"
	}
	if err := platform.StartTelemetry(ctx, addr, metrics); err != nil {
		return err
	}
	db, err := platform.OpenDB(ctx, c)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := platform.CheckSchema(ctx, db); err != nil {
		return err
	}
	metrics.SetDBStats(db.Stats)
	rc := platform.Redis(c)
	defer rc.Close()
	return messaging.RunConsumer(ctx, c.KafkaBrokers, c.KafkaTopic, feed.NewBehaviorProcessor(store.New(db), feed.ObserveCache(feed.NewRedisCache(rc), metrics.ObserveCache)), metrics)
}
