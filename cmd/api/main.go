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
	engine := feed.New(repo, feed.NewRedisCache(redis), feed.Config{FanoutThreshold: cfg.FanoutThreshold})
	files, err := media.NewLocal(cfg.MediaDir)
	if err != nil {
		return err
	}
	app := &httpapi.Server{Repo: repo, Core: core.New(repo, core.Config{SessionTTL: cfg.SessionTTL}), Feed: engine, Media: files, SecureCookie: cfg.SecureCookie}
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
