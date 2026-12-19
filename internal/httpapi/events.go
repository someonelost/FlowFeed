package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"strata/internal/domain"
)

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if s.StreamContext != nil {
		ctx, cancel := context.WithCancel(r.Context())
		stop := context.AfterFunc(s.StreamContext, cancel)
		defer stop()
		defer cancel()
		r = r.WithContext(ctx)
	}
	if r.URL.RawQuery != "" {
		fail(w, domain.ErrInvalid)
		return
	}
	repo, ok := s.socialRepository(w)
	if !ok {
		return
	}
	if s.Stream == nil {
		respond(w, 503, map[string]any{"error": map[string]string{"code": "unavailable", "message": "实时消息服务暂不可用，请稍后重试。"}})
		return
	}
	after := int64(0)
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		var err error
		after, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || after < 0 {
			fail(w, domain.ErrInvalid)
			return
		}
	}
	wake, cancel, err := s.Stream.Subscribe(actor(r))
	if err != nil {
		rateLimited(w)
		return
	}
	defer cancel()
	head, err := repo.RealtimeHead(r.Context(), actor(r))
	if err != nil {
		fail(w, err)
		return
	}
	if after > head {
		fail(w, domain.ErrInvalid)
		return
	}
	if r.Header.Get("Last-Event-ID") == "" {
		after = head
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	// Bound a single write, not the longer idle interval between heartbeats.
	send := func(format string, args ...any) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return err
		}
		return controller.Flush()
	}
	write := func(kind string, cursor int64) error {
		return send("id: %d\nevent: %s\ndata: {\"cursor\":%d}\n\n", cursor, kind, cursor)
	}
	snapshot := func(cursor int64) error {
		if err := write("snapshot", cursor); err != nil {
			return err
		}
		after = cursor
		return nil
	}
	if err = snapshot(after); err != nil {
		return
	}
	if s.Metrics != nil {
		s.Metrics.StreamsActive.Add(1)
		defer func() { s.Metrics.StreamsActive.Add(-1); s.Metrics.StreamsClosed.Add(1) }()
	}
	drain := func() error {
		head, err := repo.RealtimeHead(r.Context(), actor(r))
		if err != nil {
			return err
		}
		if head-after > 500 {
			// Events contain only invalidations. One snapshot makes the client
			// refresh both durable views without replaying unbounded history.
			return snapshot(head)
		}
		for batch := 0; batch < 5; batch++ {
			events, err := repo.RealtimeEvents(r.Context(), actor(r), after, 100)
			if err != nil {
				return err
			}
			for _, event := range events {
				if event.Kind != "message" && event.Kind != "notification" {
					return domain.ErrInvalid
				}
				if event.ID <= after {
					return domain.ErrInvalid
				}
				if event.ID != after+1 {
					// Retention can remove invalidation history. A snapshot refreshes
					// both durable views and advances beyond the missing sequence.
					head, err = repo.RealtimeHead(r.Context(), actor(r))
					if err != nil {
						return err
					}
					if head < event.ID {
						return domain.ErrInvalid
					}
					return snapshot(head)
				}
				if err = write(event.Kind, event.ID); err != nil {
					return err
				}
				after = event.ID
			}
			if len(events) < 100 {
				if head > after {
					return snapshot(head)
				}
				return nil
			}
		}
		head, err = repo.RealtimeHead(r.Context(), actor(r))
		if err != nil {
			return err
		}
		if head > after {
			return snapshot(head)
		}
		return nil
	}
	if err = drain(); err != nil {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-wake:
			if _, err = s.Core.Authenticate(r.Context(), token(r)); err != nil {
				return
			}
			if err = drain(); err != nil {
				return
			}
		case <-heartbeat.C:
			if _, err = s.Core.Authenticate(r.Context(), token(r)); err != nil {
				return
			}
			if err = drain(); err != nil {
				return
			}
			if send(": heartbeat\n\n") != nil {
				return
			}
		}
	}
}
