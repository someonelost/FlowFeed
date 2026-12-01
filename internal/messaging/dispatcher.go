package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"

	"flowfeed/internal/domain"
	"github.com/segmentio/kafka-go"
)

func RunDispatcher(ctx context.Context, repo domain.Repository, rabbit *RabbitPublisher, kafkaWriter *kafka.Writer) error {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	owner := hex.EncodeToString(raw[:])
	defer rabbit.Close()
	defer kafkaWriter.Close()
	for ctx.Err() == nil {
		// One-row leases avoid holding a batch while a broker is unavailable. A
		// timeout is shorter than the lease; expired claims can be safely reclaimed.
		rows, err := repo.ClaimOutbox(ctx, owner, 1, time.Now().Add(30*time.Second).UnixMilli())
		if err != nil {
			slog.Error("outbox claim", "error", err)
			if !pause(ctx, time.Second) {
				break
			}
			continue
		}
		if len(rows) == 0 {
			if !pause(ctx, 200*time.Millisecond) {
				break
			}
			continue
		}
		for _, e := range rows {
			pubctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			switch e.Target {
			case "rabbit":
				err = rabbit.Publish(pubctx, e)
			case "kafka":
				err = PublishKafka(pubctx, kafkaWriter, e)
			default:
				err = fmt.Errorf("unknown event target %q", e.Target)
			}
			cancel()
			if err != nil {
				delay := time.Second * time.Duration(1<<min(e.Attempts, 8))
				if ferr := repo.FailOutbox(ctx, e.ID, owner, err.Error(), time.Now().Add(delay).UnixMilli()); ferr != nil {
					slog.Error("outbox failure update", "error", ferr)
				}
				slog.Error("outbox delivery", "event", e.ID, "error", err)
				continue
			}
			if err = repo.AckOutbox(ctx, e.ID, owner); err != nil {
				slog.Error("outbox ack", "event", e.ID, "error", err)
			}
		}
	}
	return ctx.Err()
}
