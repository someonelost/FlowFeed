package main

import (
	"context"
	"errors"
	"flowfeed/internal/messaging"
	"flowfeed/internal/platform"
	store "flowfeed/internal/storage/mysql"
	"log/slog"
	"os"
)

func main() {
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("dispatcher", "error", err)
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
	db, err := platform.OpenDB(ctx, c)
	if err != nil {
		return err
	}
	defer db.Close()
	return messaging.RunDispatcher(ctx, store.New(db), messaging.NewRabbitPublisher(c.RabbitURL), messaging.KafkaWriter(c.KafkaBrokers, c.KafkaTopic))
}
