package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"flowfeed/internal/domain"
)

type socialCoreRepo struct {
	domain.Repository
	domain.SocialRepository
	sent  domain.DirectMessage
	calls int
}

func (r *socialCoreRepo) SendDirectMessage(ctx context.Context, a, b int64, body, id string, at int64) (domain.DirectMessage, error) {
	r.calls++
	r.sent = domain.DirectMessage{ID: 1, SenderID: a, RecipientID: b, Body: body, CreatedAt: at}
	return r.sent, nil
}

func TestSocialMessageValidatesBeforePersistence(t *testing.T) {
	r := &socialCoreRepo{}
	s := New(r, Config{})
	ctx := context.Background()
	for _, item := range []struct {
		a, b     int64
		body, id string
	}{{0, 2, "内容", "id"}, {1, 1, "内容", "id"}, {1, 2, "  ", "id"}, {1, 2, strings.Repeat("文", 2001), "id"}, {1, 2, "内容", "bad/id"}, {1, 2, "\x00", "id"}} {
		if _, err := s.SendMessage(ctx, item.a, item.b, item.body, item.id); err == nil {
			t.Fatalf("invalid message accepted: %+v", item)
		}
	}
	if r.calls != 0 {
		t.Fatal("invalid message reached persistence")
	}
	m, err := s.SendMessage(ctx, 1, 2, "  独立实现的私信\n测试  ", "request-1")
	if err != nil || m.Body != "独立实现的私信\n测试" || r.calls != 1 {
		t.Fatalf("message %+v %v", m, err)
	}
	if _, err = s.SendMessage(ctx, 0, 2, "内容", "id"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
}
