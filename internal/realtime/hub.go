// Package realtime carries advisory wakeups. Durable SQL cursors, not Redis
// pubsub delivery, determine which invalidations a client must receive.
package realtime

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"
)

var ErrConnectionLimit = errors.New("realtime connection limit")

type Hub struct {
	client   redis.UniversalClient
	mu       sync.Mutex
	next     uint64
	watchers map[int64]map[uint64]chan struct{}
	total    int
}

func New(client redis.UniversalClient) *Hub {
	return &Hub{client: client, watchers: map[int64]map[uint64]chan struct{}{}}
}

// Subscribe shares one Redis subscription per API process, and bounds local
// connections. A buffer of one coalesces bursts without retaining payloads.
func (h *Hub) Subscribe(user int64) (<-chan struct{}, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if user <= 0 || len(h.watchers[user]) >= 3 || h.total >= 512 {
		return nil, nil, ErrConnectionLimit
	}
	if h.watchers[user] == nil {
		h.watchers[user] = map[uint64]chan struct{}{}
	}
	h.next++
	id := h.next
	ch := make(chan struct{}, 1)
	h.watchers[user][id] = ch
	h.total++
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.watchers[user], id)
			h.total--
			if len(h.watchers[user]) == 0 {
				delete(h.watchers, user)
			}
		})
	}
	return ch, cancel, nil
}
func (h *Hub) wake(user int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.watchers[user] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
func (h *Hub) Notify(ctx context.Context, user int64) {
	if user <= 0 {
		return
	}
	if h.client != nil {
		if h.client.Publish(ctx, "flowfeed:realtime:"+strconv.FormatInt(user, 10), "1").Err() == nil {
			return
		}
	}
	// Healthy pubsub already wakes this process; only fall back locally when
	// Redis is absent/unavailable, avoiding two reads for the same local write.
	h.wake(user)
}

// Run reconnects through go-redis. If Redis is unavailable, the HTTP stream's
// slower SQL reconciliation remains authoritative and no business write fails.
func (h *Hub) Run(ctx context.Context) {
	if h.client == nil {
		<-ctx.Done()
		return
	}
	sub := h.client.PSubscribe(ctx, "flowfeed:realtime:*")
	defer sub.Close()
	messages := sub.Channel(redis.WithChannelSize(64))
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-messages:
			if !ok {
				return
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(m.Channel, "flowfeed:realtime:"), 10, 64)
			if err == nil {
				h.wake(id)
			}
		}
	}
}
