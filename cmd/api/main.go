package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"strata/internal/core"
	"strata/internal/feed"
	"strata/internal/httpapi"
	"strata/internal/media"
	"strata/internal/platform"
	"strata/internal/realtime"
	store "strata/internal/storage/mysql"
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
	schemaCtx, cancelSchema := context.WithTimeout(ctx, 5*time.Second)
	err = platform.CheckSchema(schemaCtx, db)
	cancelSchema()
	if err != nil {
		return err
	}
	redis := platform.Redis(cfg)
	defer redis.Close()
	ctx, cancelTasks := context.WithCancel(ctx)
	var tasks sync.WaitGroup
	defer stopBackground(cancelTasks, &tasks, 5*time.Second)
	repo := store.New(db)
	stream := realtime.New(redis)
	repo.SetRealtimeNotifier(stream.Notify)
	tasks.Go(func() { stream.Run(ctx) })
	metrics := &platform.Metrics{}
	metrics.SetDBStats(db.Stats)
	tasks.Go(func() { platform.TrackBacklog(ctx, db, metrics) })
	brokerMetrics, err := platform.NewBrokerMonitor(platform.BrokerMonitorConfig{RabbitManagementURL: cfg.RabbitManagementURL, RabbitURL: cfg.RabbitURL, KafkaBrokers: cfg.KafkaBrokers, KafkaTopic: cfg.KafkaTopic, Interval: 15 * time.Second}, metrics)
	if err != nil {
		return err
	}
	tasks.Go(func() { brokerMetrics.Run(ctx) })
	diagnostics := platform.NewStatusReporter(platform.StatusProbes{SQL: db.PingContext, Redis: func(ctx context.Context) error { return redis.Ping(ctx).Err() }, Dependencies: metrics.DependencySamples, Backlog: metrics.BacklogStatus, MediaWritesPaused: func() bool { return metrics.MediaWritesDisabled.Load() }})
	tasks.Go(func() { diagnostics.Run(ctx) })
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
	service := core.New(repo, core.Config{SessionTTL: cfg.SessionTTL, OnCleanupFailure: func(kind string) {
		if kind == "upload" {
			metrics.CleanupUploadFailures.Add(1)
		} else {
			metrics.CleanupAssetFailures.Add(1)
		}
	}})
	repo.SetPublicationFileCheck(files.Exists)
	repo.SetVideoProbe(files.ProbeVideo)
	tasks.Go(func() {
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
			now := time.Now()
			probe, stop := context.WithTimeout(ctx, 2*time.Second)
			used, objects, oldest, err := repo.MediaCleanupStats(probe, now.UnixMilli(), now.Add(-24*time.Hour).UnixMilli())
			stop()
			if err == nil {
				metrics.MediaBudgetBytes.Store(used)
				metrics.MediaBudgetObjects.Store(objects)
				metrics.CleanupOldestSeconds.Store(oldest)
				metrics.CleanupSampleUnix.Store(now.Unix())
			} else if ctx.Err() == nil {
				slog.Warn("media cleanup metrics sample", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	app := &httpapi.Server{Repo: repo, Core: service, Feed: engine, Media: files, Metrics: metrics, Stream: stream, SecureCookie: cfg.SecureCookie, PublicOrigin: cfg.PublicOrigin, TrustedProxies: cfg.TrustedProxies, StreamContext: ctx, Diagnostics: diagnostics.Report}
	server := &http.Server{Addr: cfg.Addr, Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	slog.Info("api listening", "addr", cfg.Addr)
	return serve(ctx, server, listener, 10*time.Second)
}

func stopBackground(cancel context.CancelFunc, tasks *sync.WaitGroup, grace time.Duration) {
	cancel()
	done := make(chan struct{})
	go func() { tasks.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(grace):
		slog.Warn("API background shutdown deadline exceeded")
	}
}

func serve(ctx context.Context, server *http.Server, listener net.Listener, grace time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		err := server.Shutdown(shutdown)
		if err != nil {
			_ = server.Close()
		}
		if listenErr := <-done; !errors.Is(listenErr, http.ErrServerClosed) {
			return listenErr
		}
		return err
	}
}
