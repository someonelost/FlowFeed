package main

import (
	"context"
	"errors"
	"flowfeed/internal/messaging"
	"flowfeed/internal/platform"
	store "flowfeed/internal/storage/mysql"
	"log/slog"
	"os"
	"time"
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
	if err := platform.CheckSchema(ctx, db); err != nil {
		return err
	}
	metrics := &platform.Metrics{}
	metrics.EnableDispatch()
	metrics.SetDBStats(db.Stats)
	addr := os.Getenv("METRICS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9093"
	}
	if err := platform.StartTelemetry(ctx, addr, metrics); err != nil {
		return err
	}
	brokerMetrics, err := platform.NewBrokerMonitor(platform.BrokerMonitorConfig{RabbitManagementURL: c.RabbitManagementURL, RabbitURL: c.RabbitURL, KafkaBrokers: c.KafkaBrokers, KafkaTopic: c.KafkaTopic, Interval: 15 * time.Second}, metrics)
	if err != nil {
		return err
	}
	go brokerMetrics.Run(ctx)
	return messaging.RunDispatcherWithConfig(ctx, store.New(db), messaging.NewRabbitPublisher(c.RabbitURL), messaging.KafkaWriter(c.KafkaBrokers, c.KafkaTopic), messaging.DispatcherConfig{RabbitWorkers: c.DispatchRabbitWorkers, KafkaWorkers: c.DispatchKafkaWorkers, OnObservation: func(sample messaging.DispatchObservation) {
		metrics.ObserveDispatch(sample.Target, sample.Operation, sample.Outcome, sample.Duration)
	}})
}
