package messaging

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
	"github.com/segmentio/kafka-go"
)

type dispatchClaim struct {
	owner, target, id string
	limit             int
	until             int64
}
type dispatchFailure struct {
	id, owner, message string
	next               int64
}
type dispatcherRepoFake struct {
	mu        sync.Mutex
	queue     map[string][]domain.Event
	claims    []dispatchClaim
	owners    map[string]string
	acked     []string
	failures  []dispatchFailure
	onAck     func(string)
	onFailure func(dispatchFailure)
	onClaim   func()
	ackError  error
}

func newDispatcherRepoFake(perTarget int) *dispatcherRepoFake {
	r := &dispatcherRepoFake{queue: map[string][]domain.Event{}, owners: map[string]string{}}
	for _, target := range []string{"rabbit", "kafka"} {
		for n := 0; n < perTarget; n++ {
			r.queue[target] = append(r.queue[target], domain.Event{ID: fmt.Sprintf("%s-%d", target, n), Target: target})
		}
	}
	return r
}
func (r *dispatcherRepoFake) ClaimOutboxTarget(ctx context.Context, owner, target string, limit int, until int64) ([]domain.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue[target]) == 0 {
		return []domain.Event{}, nil
	}
	e := r.queue[target][0]
	r.queue[target] = r.queue[target][1:]
	r.claims = append(r.claims, dispatchClaim{owner: owner, target: target, id: e.ID, limit: limit, until: until})
	r.owners[e.ID] = owner
	if r.onClaim != nil {
		r.onClaim()
	}
	return []domain.Event{e}, nil
}
func (r *dispatcherRepoFake) AckOutbox(_ context.Context, id, owner string) error {
	r.mu.Lock()
	if r.owners[id] != owner {
		r.mu.Unlock()
		return domain.ErrConflict
	}
	r.acked = append(r.acked, id)
	hook, err := r.onAck, r.ackError
	r.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return err
}
func (r *dispatcherRepoFake) FailOutbox(_ context.Context, id, owner, message string, next int64) error {
	r.mu.Lock()
	if r.owners[id] != owner {
		r.mu.Unlock()
		return domain.ErrConflict
	}
	failure := dispatchFailure{id, owner, message, next}
	r.failures = append(r.failures, failure)
	hook := r.onFailure
	r.mu.Unlock()
	if hook != nil {
		hook(failure)
	}
	return nil
}
func launchDispatcherTest(t *testing.T, repo domain.TargetOutboxRepository, cfg DispatcherConfig, factory func(string, int) dispatchPublisher) (context.Context, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- runDispatcher(ctx, repo, cfg, factory); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("dispatcher did not stop after cancellation")
		}
	})
	return ctx, cancel, done
}
func dispatchReceive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("waiting for dispatcher signal: %v", ctx.Err())
		var zero T
		return zero
	}
}

func TestDispatcherBrokerLanesProgressIndependently(t *testing.T) {
	for _, blocked := range []string{"rabbit", "kafka"} {
		t.Run(blocked+" blocked", func(t *testing.T) {
			healthy := "kafka"
			if blocked == "kafka" {
				healthy = "rabbit"
			}
			repo := newDispatcherRepoFake(1)
			entered := make(chan struct{})
			acked := make(chan string, 1)
			repo.onAck = func(id string) { acked <- id }
			ctx, cancel, done := launchDispatcherTest(t, repo, DispatcherConfig{}, func(target string, _ int) dispatchPublisher {
				return dispatchPublisher{publish: func(ctx context.Context, _ domain.Event) error {
					if target == blocked {
						close(entered)
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}}
			})
			dispatchReceive(t, ctx, entered)
			if got := dispatchReceive(t, ctx, acked); got != healthy+"-0" {
				t.Fatalf("other broker did not progress: %s", got)
			}
			cancel()
			if err := dispatchReceive(t, context.Background(), done); !errors.Is(err, context.Canceled) {
				t.Fatalf("stop: %v", err)
			}
			repo.mu.Lock()
			defer repo.mu.Unlock()
			if len(repo.failures) != 0 {
				t.Fatalf("shutdown penalized blocked send: %#v", repo.failures)
			}
			for _, claim := range repo.claims {
				if claim.limit != 1 || !strings.Contains(claim.owner, ":"+claim.target+":") {
					t.Fatalf("claim not scoped to lane: %#v", claim)
				}
			}
		})
	}
}

func TestDispatcherBoundedWorkersDoNotPreleaseWaitingBatches(t *testing.T) {
	repo := newDispatcherRepoFake(20)
	entered := make(chan string, 5)
	var mu sync.Mutex
	active := map[string]int{}
	maxActive := map[string]int{}
	closed := 0
	ctx, cancel, done := launchDispatcherTest(t, repo, DispatcherConfig{RabbitWorkers: 3, KafkaWorkers: 2}, func(target string, _ int) dispatchPublisher {
		return dispatchPublisher{
			publish: func(ctx context.Context, _ domain.Event) error {
				mu.Lock()
				active[target]++
				maxActive[target] = max(maxActive[target], active[target])
				mu.Unlock()
				entered <- target
				<-ctx.Done()
				mu.Lock()
				active[target]--
				mu.Unlock()
				return ctx.Err()
			},
			close: func() { mu.Lock(); closed++; mu.Unlock() },
		}
	})
	for n := 0; n < 5; n++ {
		dispatchReceive(t, ctx, entered)
	}
	repo.mu.Lock()
	if len(repo.claims) != 5 {
		t.Fatalf("preleased waiting work: %d claims for 5 occupied slots", len(repo.claims))
	}
	seen := map[string]bool{}
	for _, claim := range repo.claims {
		if claim.limit != 1 || claim.until <= time.Now().UnixMilli() || seen[claim.owner] {
			t.Fatalf("invalid/nonunique lease %#v", claim)
		}
		seen[claim.owner] = true
	}
	repo.mu.Unlock()
	cancel()
	if err := dispatchReceive(t, context.Background(), done); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if maxActive["rabbit"] != 3 || maxActive["kafka"] != 2 || active["rabbit"] != 0 || active["kafka"] != 0 || closed != 5 {
		t.Fatalf("worker bounds/cleanup: max=%v active=%v closed=%d", maxActive, active, closed)
	}
}

func TestDispatcherPublishFailureKeepsOwnerAndExponentialRetry(t *testing.T) {
	repo := newDispatcherRepoFake(0)
	repo.queue["rabbit"] = []domain.Event{{ID: "failed", Target: "rabbit", Attempts: 3}}
	failed := make(chan dispatchFailure, 1)
	repo.onFailure = func(f dispatchFailure) { failed <- f }
	before := time.Now().UnixMilli()
	ctx, cancel, done := launchDispatcherTest(t, repo, DispatcherConfig{}, func(string, int) dispatchPublisher {
		return dispatchPublisher{publish: func(context.Context, domain.Event) error { return errors.New("broker unavailable") }}
	})
	failure := dispatchReceive(t, ctx, failed)
	after := time.Now().UnixMilli()
	cancel()
	dispatchReceive(t, context.Background(), done)
	repo.mu.Lock()
	defer repo.mu.Unlock()
	if len(repo.acked) != 0 || len(repo.failures) != 1 || failure.owner != repo.owners["failed"] || failure.message != "broker unavailable" || failure.next < before+8000 || failure.next > after+8000 {
		t.Fatalf("wrong retry/ACK: %#v, acked=%v", failure, repo.acked)
	}
}

func TestDispatcherDoesNotStartPublicationAfterCancelledClaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	repo := newDispatcherRepoFake(0)
	repo.queue["rabbit"] = []domain.Event{{ID: "shutdown", Target: "rabbit"}}
	repo.onClaim = cancel
	var mu sync.Mutex
	published := 0
	err := runDispatcher(ctx, repo, DispatcherConfig{}, func(string, int) dispatchPublisher {
		return dispatchPublisher{publish: func(context.Context, domain.Event) error {
			mu.Lock()
			published++
			mu.Unlock()
			return nil
		}}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stop: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if published != 0 {
		t.Fatalf("started %d publications after the claim cancelled the parent", published)
	}
}

func TestDispatcherConfirmedPublicationAckFailureDoesNotBecomePublishFailure(t *testing.T) {
	repo := newDispatcherRepoFake(0)
	repo.queue["kafka"] = []domain.Event{{ID: "confirmed", Target: "kafka"}}
	repo.ackError = errors.New("SQL unavailable")
	acknowledged := make(chan string, 1)
	repo.onAck = func(id string) { acknowledged <- id }
	var mu sync.Mutex
	var observations []DispatchObservation
	ctx, cancel, done := launchDispatcherTest(t, repo, DispatcherConfig{OnObservation: func(o DispatchObservation) { mu.Lock(); observations = append(observations, o); mu.Unlock() }}, func(string, int) dispatchPublisher {
		return dispatchPublisher{publish: func(context.Context, domain.Event) error { return nil }}
	})
	if got := dispatchReceive(t, ctx, acknowledged); got != "confirmed" {
		t.Fatal(got)
	}
	cancel()
	dispatchReceive(t, context.Background(), done)
	repo.mu.Lock()
	if len(repo.failures) != 0 {
		t.Fatal("confirmed publication incorrectly marked as broker failure")
	}
	repo.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, o := range observations {
		if o.Target == "kafka" && o.Operation == "ack" && o.Outcome == "error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing bounded ACK error observation: %#v", observations)
	}
}

func TestDispatcherRejectsPayloadTargetMismatchWithoutCrossPublishing(t *testing.T) {
	repo := newDispatcherRepoFake(0)
	repo.queue["rabbit"] = []domain.Event{{ID: "mismatch", Target: "kafka"}}
	failed := make(chan dispatchFailure, 1)
	repo.onFailure = func(f dispatchFailure) { failed <- f }
	var mu sync.Mutex
	published := 0
	ctx, cancel, done := launchDispatcherTest(t, repo, DispatcherConfig{}, func(string, int) dispatchPublisher {
		return dispatchPublisher{publish: func(context.Context, domain.Event) error { mu.Lock(); published++; mu.Unlock(); return nil }}
	})
	failure := dispatchReceive(t, ctx, failed)
	cancel()
	dispatchReceive(t, context.Background(), done)
	mu.Lock()
	defer mu.Unlock()
	if published != 0 || !strings.Contains(failure.message, "does not match claimed lane") {
		t.Fatalf("cross-target publication: %d %#v", published, failure)
	}
}

func TestDispatcherConfigBoundsConcurrency(t *testing.T) {
	for _, cfg := range []DispatcherConfig{{RabbitWorkers: -1}, {KafkaWorkers: -1}, {RabbitWorkers: 9}, {KafkaWorkers: 9}} {
		if _, err := cfg.normalized(); err == nil {
			t.Fatalf("accepted unsafe config: %#v", cfg)
		}
	}
	cfg, err := (DispatcherConfig{}).normalized()
	if err != nil || cfg.RabbitWorkers != 1 || cfg.KafkaWorkers != 1 {
		t.Fatalf("defaults: %#v %v", cfg, err)
	}
}

type dispatcherLegacyRepository struct{ domain.Repository }

func TestDispatcherRequiresTargetClaimCapability(t *testing.T) {
	err := RunDispatcher(context.Background(), dispatcherLegacyRepository{}, &RabbitPublisher{}, &kafka.Writer{})
	if err == nil || !strings.Contains(err.Error(), "target-specific") {
		t.Fatalf("legacy repository silently accepted: %v", err)
	}
}
