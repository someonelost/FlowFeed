package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"flowfeed/internal/domain"
	"github.com/segmentio/kafka-go"
)

// DispatchObservation contains bounded labels only. OnObservation can be called
// by different lanes concurrently and must be thread-safe and non-blocking.
// Operations: claim, publish, ack, retry. Outcomes: started (publish only), ok,
// empty (claim only), error. Event IDs and error text stay in structured logs.
type DispatchObservation struct {
	Target, Operation, Outcome string
	Duration                   time.Duration
}

type DispatcherConfig struct {
	RabbitWorkers, KafkaWorkers int
	OnObservation               func(DispatchObservation)
}

const (
	dispatchLease       = 30 * time.Second
	dispatchClaimWait   = 5 * time.Second
	dispatchPublishWait = 10 * time.Second
	dispatchSettleWait  = 5 * time.Second
)

func (c DispatcherConfig) normalized() (DispatcherConfig, error) {
	if c.RabbitWorkers == 0 {
		c.RabbitWorkers = 1
	}
	if c.KafkaWorkers == 0 {
		c.KafkaWorkers = 1
	}
	if c.RabbitWorkers < 1 || c.RabbitWorkers > 8 || c.KafkaWorkers < 1 || c.KafkaWorkers > 8 {
		return c, fmt.Errorf("dispatcher workers per target must be between 1 and 8")
	}
	return c, nil
}

// RunDispatcher preserves the original entrypoint and uses one lane per broker.
func RunDispatcher(ctx context.Context, repo domain.Repository, rabbit *RabbitPublisher, kafkaWriter *kafka.Writer) error {
	return RunDispatcherWithConfig(ctx, repo, rabbit, kafkaWriter, DispatcherConfig{})
}

// RunDispatcherWithConfig owns and closes the supplied publishers. Rabbit lanes
// each own a publisher/channel; Kafka's writer supports concurrent writes.
// Target-specific claims are required: an old repository fails explicitly rather
// than silently leasing and delaying another broker's events.
func RunDispatcherWithConfig(ctx context.Context, repo domain.Repository, rabbit *RabbitPublisher, kafkaWriter *kafka.Writer, cfg DispatcherConfig) error {
	if rabbit == nil || kafkaWriter == nil {
		return fmt.Errorf("dispatcher requires both publishers")
	}
	defer rabbit.Close()
	defer kafkaWriter.Close()
	targetRepo, ok := repo.(domain.TargetOutboxRepository)
	if !ok {
		return fmt.Errorf("dispatcher repository requires target-specific outbox claims")
	}
	factory := func(target string, lane int) dispatchPublisher {
		if target == "rabbit" {
			publisher := rabbit
			if lane > 0 {
				publisher = &RabbitPublisher{url: rabbit.url, topology: rabbit.topology}
			}
			return dispatchPublisher{publish: publisher.Publish, close: publisher.Close}
		}
		return dispatchPublisher{publish: func(ctx context.Context, e domain.Event) error { return PublishKafka(ctx, kafkaWriter, e) }}
	}
	return runDispatcher(ctx, targetRepo, cfg, factory)
}

type dispatchPublisher struct {
	publish func(context.Context, domain.Event) error
	close   func()
}

func runDispatcher(ctx context.Context, repo domain.TargetOutboxRepository, cfg DispatcherConfig, factory func(string, int) dispatchPublisher) error {
	cfg, err := cfg.normalized()
	if err != nil {
		return err
	}
	var raw [16]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return err
	}
	runID := hex.EncodeToString(raw[:])
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fatal := make(chan error, 1)
	var workers sync.WaitGroup
	for _, group := range []struct {
		target string
		count  int
	}{{"rabbit", cfg.RabbitWorkers}, {"kafka", cfg.KafkaWorkers}} {
		for lane := 0; lane < group.count; lane++ {
			publisher := factory(group.target, lane)
			if publisher.publish == nil {
				cancel()
				workers.Wait()
				return fmt.Errorf("dispatcher %s lane has no publisher", group.target)
			}
			owner := fmt.Sprintf("%s:%s:%d", runID, group.target, lane)
			workers.Add(1)
			go func(target, owner string, publisher dispatchPublisher) {
				defer workers.Done()
				if publisher.close != nil {
					defer publisher.close()
				}
				if err := dispatchLane(ctx, repo, target, owner, publisher.publish, cfg); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					select {
					case fatal <- err:
					default:
					}
					cancel()
				}
			}(group.target, owner, publisher)
		}
	}
	workers.Wait()
	select {
	case err := <-fatal:
		return err
	default:
		return ctx.Err()
	}
}

func dispatchLane(ctx context.Context, repo domain.TargetOutboxRepository, target, owner string, publish func(context.Context, domain.Event) error, cfg DispatcherConfig) error {
	observe := func(operation, outcome string, start time.Time) {
		if cfg.OnObservation != nil {
			cfg.OnObservation(DispatchObservation{Target: target, Operation: operation, Outcome: outcome, Duration: time.Since(start)})
		}
	}
	for ctx.Err() == nil {
		// A slot leases exactly one event, then publishes it immediately. No batch
		// sits in memory with its lease ticking while another publication waits.
		// 30s covers claim (5s), publication (10s), settlement (5s) and 10s
		// headroom. Independent knobs must not invalidate this budget.
		leaseUntil := time.Now().Add(dispatchLease).UnixMilli()
		start := time.Now()
		claimctx, cancel := context.WithTimeout(ctx, dispatchClaimWait)
		rows, err := repo.ClaimOutboxTarget(claimctx, owner, target, 1, leaseUntil)
		cancel()
		if err != nil {
			observe("claim", "error", start)
			if ctx.Err() != nil {
				break
			}
			slog.Error("outbox claim", "target", target, "owner", owner, "error", err)
			if !pause(ctx, time.Second) {
				break
			}
			continue
		}
		if len(rows) == 0 {
			observe("claim", "empty", start)
			if !pause(ctx, 200*time.Millisecond) {
				break
			}
			continue
		}
		observe("claim", "ok", start)
		if len(rows) != 1 {
			return fmt.Errorf("dispatcher %s claim returned %d events for one slot", target, len(rows))
		}
		if ctx.Err() != nil {
			break
		}
		e := rows[0]
		start = time.Now()
		observe("publish", "started", start)
		if e.Target != target {
			err = fmt.Errorf("outbox payload target %q does not match claimed lane %q", e.Target, target)
		} else {
			pubctx, cancel := context.WithTimeout(ctx, dispatchPublishWait)
			err = publish(pubctx, e)
			cancel()
		}
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		observe("publish", outcome, start)
		if ctx.Err() != nil {
			// Shutdown does not penalize attempts. The lease expires and a later
			// dispatcher reclaims it; a confirmed send may be duplicated safely.
			break
		}
		start = time.Now()
		settlectx, cancel := context.WithTimeout(ctx, dispatchSettleWait)
		if err != nil {
			delay := time.Second * time.Duration(1<<min(max(e.Attempts, 0), 8))
			failure := repo.FailOutbox(settlectx, e.ID, owner, err.Error(), time.Now().Add(delay).UnixMilli())
			cancel()
			outcome = "ok"
			if failure != nil {
				outcome = "error"
				slog.Error("outbox failure update", "target", target, "event", e.ID, "error", failure)
			}
			observe("retry", outcome, start)
			slog.Error("outbox delivery", "target", target, "event", e.ID, "error", err)
			continue
		}
		err = repo.AckOutbox(settlectx, e.ID, owner)
		cancel()
		outcome = "ok"
		if err != nil {
			outcome = "error"
			slog.Error("outbox ack", "target", target, "event", e.ID, "error", err)
		}
		observe("ack", outcome, start)
	}
	return ctx.Err()
}
