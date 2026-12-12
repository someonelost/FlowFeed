package messaging

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func TestRabbitHandshakeBudgetAndCredentialRedaction(t *testing.T) {
	peer, socket := net.Pipe()
	defer peer.Close()
	p := NewRabbitPublisher("amqp://demo:testing-only@127.0.0.1:5672/")
	p.dial = func(context.Context, string, string) (net.Conn, error) { return socket, nil }
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := p.Publish(ctx, domain.Event{ID: "unchanged"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("handshake not bounded: %v", err)
	}
	const marker = "synthetic-example-secret"
	err = RunWorker(t.Context(), "amqp://u:"+marker+"@127.0.0.1:bad/", nil, nil)
	if err == nil || strings.Contains(err.Error(), marker) {
		t.Fatalf("invalid URL was not rejected safely: %v", err)
	}
	err = rabbitFailure(t.Context(), "write", errors.New(marker))
	if strings.Contains(err.Error(), marker) {
		t.Fatal("raw transport error escaped")
	}
}

// gateRabbitWrite deliberately stalls a real connection at an application
// write. Closing the tracked transport releases the underlying writer.
type gateRabbitWrite struct {
	net.Conn
	mu               sync.Mutex
	closed           chan struct{}
	once             sync.Once
	block            bool
	blockDeclaration bool
}

func (c *gateRabbitWrite) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}
func (c *gateRabbitWrite) Write(b []byte) (int, error) {
	c.mu.Lock()
	block := c.block || c.blockDeclaration && len(b) >= 11 && b[0] == 1 && b[7] == 0 && b[8] == 50 && b[9] == 0 && b[10] == 10
	c.mu.Unlock()
	if block {
		<-c.closed
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

func TestRabbitPublishAndTopologyBudgetIntegration(t *testing.T) {
	endpoint := os.Getenv("FLOWFEED_TEST_RABBIT")
	if endpoint == "" {
		t.Skip("set FLOWFEED_TEST_RABBIT")
	}
	tag := "flowfeed.test.timeout." + time.Now().Format("150405.000000000")
	topology := rabbitTopology{tag + ".tasks", tag + ".dead", tag + ".retry", time.Second}
	run := func(declaration bool) {
		p := NewRabbitPublisher(endpoint)
		p.topology = topology
		defer p.Close()
		var conn *gateRabbitWrite
		p.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			raw, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			conn = &gateRabbitWrite{Conn: raw, closed: make(chan struct{}), blockDeclaration: declaration}
			return conn, nil
		}
		if !declaration {
			if err := p.open(); err != nil {
				t.Fatal(err)
			}
			conn.mu.Lock()
			conn.block = true
			conn.mu.Unlock()
		}
		event := domain.Event{ID: tag, Type: "test", OccurredAt: domain.NowMS()}
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		err := p.Publish(ctx, event)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected bounded blocked AMQP operation (declaration=%v): %v", declaration, err)
		}
		p.dial = nil
		if err = p.Publish(t.Context(), event); err != nil {
			t.Fatalf("fresh connection did not recover event %s: %v", event.ID, err)
		}
	}
	t.Cleanup(func() {
		c, ch, err := dialRabbitTopology(endpoint, topology)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseDeadline(time.Now().Add(time.Second))
		for _, q := range []string{topology.task, topology.retry, topology.dead} {
			_, _ = ch.QueueDelete(q, false, false, false)
		}
	})
	run(true)
	run(false)
}
