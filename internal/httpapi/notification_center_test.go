package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"flowfeed/internal/domain"
)

type notificationRepositoryStub struct {
	*httpRepository
	actor, before, through int64
	pageLimit              int
	ids                    []int64
	calls                  int
}

func (r *notificationRepositoryStub) NotificationEntries(_ context.Context, actor, before int64, limit int) ([]domain.NotificationEntry, error) {
	r.actor, r.before, r.pageLimit = actor, before, limit
	r.calls++
	return []domain.NotificationEntry{{Notification: domain.Notification{ID: 12, UserID: actor, ActorID: 8}, Actor: domain.NotificationActor{ID: 8, DisplayName: "其他用户"}}, {Notification: domain.Notification{ID: 11, UserID: actor, ActorID: 8}}}, nil
}
func (r *notificationRepositoryStub) NotificationSummary(_ context.Context, actor int64) (domain.NotificationSummary, error) {
	r.actor = actor
	r.calls++
	return domain.NotificationSummary{UnreadCount: 2, ThroughID: 12}, nil
}
func (r *notificationRepositoryStub) ReadNotificationsThrough(_ context.Context, actor, through int64) error {
	r.actor, r.through = actor, through
	r.calls++
	return nil
}
func (r *notificationRepositoryStub) MarkNotificationsRead(_ context.Context, actor int64, ids []int64) error {
	r.actor, r.ids = actor, ids
	r.calls++
	return nil
}

func notificationHandler(t *testing.T) (http.Handler, *notificationRepositoryStub, string) {
	t.Helper()
	s, _, base, token := testServer(t)
	repo := &notificationRepositoryStub{httpRepository: base}
	s.Repo = repo
	mux := http.NewServeMux()
	s.registerActivityRoutes(mux)
	return s.middleware(mux), repo, token
}

func TestNotificationCenterAuthenticationAndCursor(t *testing.T) {
	h, repo, token := notificationHandler(t)
	assertErrorCode(t, request(h, "GET", "/api/v1/me/notification-center", "", "", "", false), 401, "unauthorized")
	if repo.calls != 0 {
		t.Fatal("anonymous request reached notification storage")
	}
	for _, query := range []string{"?before_id=0", "?before_id=abc", "?limit=0", "?limit=51"} {
		assertErrorCode(t, request(h, "GET", "/api/v1/me/notification-center"+query, "", token, "", false), 400, "invalid_input")
	}
	w := request(h, "GET", "/api/v1/me/notification-center?limit=1&before_id=20", "", token, "", false)
	if w.Code != 200 || repo.actor != 7 || repo.before != 20 || repo.pageLimit != 2 {
		t.Fatalf("page status=%d owner=%d before=%d limit=%d body=%s", w.Code, repo.actor, repo.before, repo.pageLimit, w.Body.String())
	}
	var page struct {
		Items []domain.NotificationEntry `json:"items"`
		More  bool                       `json:"has_more"`
		Next  int64                      `json:"next_before_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || !page.More || page.Next != 12 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestNotificationReadRequiresOneExplicitOwnerScopedSelection(t *testing.T) {
	h, repo, token := notificationHandler(t)
	for _, body := range []string{`{}`, `{"through_id":0}`, `{"through_id":-1}`, `{"ids":[0]}`, `{"ids":[1],"through_id":3}`, `{"ids":[]}`} {
		assertErrorCode(t, request(h, "POST", "/api/v1/me/notification-center/read", body, token, "", false), 400, "invalid_input")
	}
	if repo.calls != 0 {
		t.Fatal("invalid selection reached storage")
	}
	w := request(h, "POST", "/api/v1/me/notification-center/read", `{"through_id":12}`, token, "", false)
	if w.Code != 200 || repo.actor != 7 || repo.through != 12 {
		t.Fatalf("fence status=%d owner=%d through=%d", w.Code, repo.actor, repo.through)
	}
	w = request(h, "POST", "/api/v1/me/notification-center/read", `{"ids":[11]}`, token, "", false)
	if w.Code != 200 || repo.actor != 7 || len(repo.ids) != 1 || repo.ids[0] != 11 {
		t.Fatalf("individual status=%d owner=%d ids=%v", w.Code, repo.actor, repo.ids)
	}
}
