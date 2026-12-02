package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"flowfeed/internal/core"
	"flowfeed/internal/feed"
	"flowfeed/internal/httpapi"
	"flowfeed/internal/media"
	"flowfeed/internal/platform"
	"flowfeed/internal/realtime"
	store "flowfeed/internal/storage/mysql"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	ctx, stop := platform.Context()
	defer stop()
	cfg, err := platform.Load()
	if err != nil {
		return err
	}
	if err := platform.StartDebug(ctx); err != nil {
		return err
	}
	db, err := platform.OpenDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	redis := platform.Redis(cfg)
	defer redis.Close()
	repo := store.New(db)
	stream := realtime.New(redis)
	repo.SetRealtimeNotifier(stream.Notify)
	go stream.Run(ctx)
	metrics := &platform.Metrics{}
	metrics.SetDBStats(db.Stats)
	go platform.TrackBacklog(ctx, db, metrics)
	brokerMetrics, err := platform.NewBrokerMonitor(platform.BrokerMonitorConfig{RabbitManagementURL: cfg.RabbitManagementURL, RabbitURL: cfg.RabbitURL, KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaTopic, Interval: 30 * time.Second}, metrics)
	if err != nil {
		return err
	}
	go brokerMetrics.Run(ctx)
	diagnostics := platform.NewStatusReporter(platform.StatusProbes{SQL: db.PingContext, Redis: func(ctx context.Context) error { return redis.Ping(ctx).Err() }, Dependencies: metrics.DependencySamples, Backlog: metrics.BacklogStatus, MediaWritesPaused: func() bool { return metrics.MediaWritesDisabled.Load() }})
	go diagnostics.Run(ctx)
	engine := feed.New(repo, feed.ObserveCache(feed.NewRedisCache(redis), metrics.ObserveCache), feed.Config{
		OnSourceRead:    metrics.ObserveSourceRead,
		FanoutThreshold: cfg.FanoutThreshold,
		HeadIndexTTL:    cfg.HeadIndexTTL, PageIndexTTL: cfg.PageIndexTTL,
		CardTTL: cfg.CardTTL, CountTTL: cfg.CountTTL,
		HotResultTTL: cfg.HotResultTTL, HotSnapshotTTL: cfg.HotSnapshotTTL,
	})
	files, err := media.NewLocal(cfg.MediaDir)
	if err != nil {
		return err
	}
	service := core.New(repo, core.Config{SessionTTL: cfg.SessionTTL})
	importCtx, importCancel := context.WithTimeout(ctx, 30*time.Second)
	_, err = service.ImportExistingMedia(importCtx, files)
	importCancel()
	if err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			cleanup, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, err := service.CleanupExpiredUploads(cleanup, files, 100)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("expired upload cleanup", "error", err)
			}
			cleanup, cancel = context.WithTimeout(ctx, 30*time.Second)
			_, err = service.CleanupUnpublishedMedia(cleanup, files, 100)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("unpublished media cleanup", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	app := &httpapi.Server{Repo: repo, Core: service, Feed: engine, Media: files, Metrics: metrics, Stream: stream, SecureCookie: cfg.SecureCookie, Diagnostics: diagnostics.Report}
	server := &http.Server{Addr: cfg.Addr, Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	slog.Info("api listening", "addr", cfg.Addr)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
