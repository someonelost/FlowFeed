package mysql

import (
	"flowfeed/internal/domain"
	"reflect"
	"strings"
	"testing"
)

func TestVideoQueryUsesStrictCompositeCursorAndParameters(t *testing.T) {
	q, args, err := videoQuery(domain.VideoQuery{Before: domain.Cursor{Time: 1000, ID: 7}, Limit: 21, AuthorIDs: []int64{4, 9}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q, "v.published_at < ? OR (v.published_at = ? AND v.id < ?)") || !strings.Contains(q, "v.author_id IN (?,?)") || !strings.HasSuffix(q, "ORDER BY v.published_at DESC, v.id DESC LIMIT ?") {
		t.Fatalf("unsafe or unstable query %s", q)
	}
	if !reflect.DeepEqual(args, []any{int64(4), int64(9), int64(1000), int64(1000), int64(7), 21}) {
		t.Fatalf("args %#v", args)
	}
}
func TestVideoQueryEmptyAuthorSetDoesNotBecomeGlobalFeed(t *testing.T) {
	q, _, err := videoQuery(domain.VideoQuery{AuthorIDs: []int64{}, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(q, "1=0") {
		t.Fatalf("empty explicit set leaks global videos: %s", q)
	}
}
func TestVideoQueryRejectsInvalidBounds(t *testing.T) {
	for _, q := range []domain.VideoQuery{{Limit: 0}, {Limit: 1001}, {Limit: 10, Before: domain.Cursor{Time: 0, ID: 1}}, {Limit: 10, Before: domain.Cursor{Time: 1, ID: 0}}} {
		if _, _, err := videoQuery(q); err == nil {
			t.Fatalf("accepted %#v", q)
		}
	}
}
func TestNewEventCreatesIndependentIdentifiersAndSignedHeat(t *testing.T) {
	a, err := newEvent("reaction.changed", "rabbit", domain.EventData{VideoID: 3, Kind: "like", Delta: -1}, 123)
	if err != nil {
		t.Fatal(err)
	}
	b, err := newEvent("behavior.recorded", "kafka", a.Data, 123)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID || len(a.ID) < 32 {
		t.Fatalf("IDs %q %q", a.ID, b.ID)
	}
	if a.OccurredAt != 123 || domain.HeatDelta(b) != -3 {
		t.Fatalf("event data lost: %#v", b)
	}
}
func TestEventNormalizationIgnoresDeliveryAttempt(t *testing.T) {
	e := domain.Event{ID: "id", Type: "x", Target: "rabbit", OccurredAt: 1, Attempts: 9}
	body, err := eventJSON(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"attempts":9`) {
		t.Fatalf("attempts in immutable payload: %s", body)
	}
}

func TestEventPayloadIdentityIgnoresDeliveryStateButRejectsChanges(t *testing.T) {
	a := domain.Event{ID: "id", Type: "x", Target: "rabbit", OccurredAt: 2, Attempts: 1, Data: domain.EventData{VideoID: 3}}
	body, err := eventJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.Attempts = 8
	if !sameEventPayload(body, b) {
		t.Fatal("delivery attempts changed immutable identity")
	}
	b.Data.VideoID = 4
	if sameEventPayload(body, b) {
		t.Fatal("conflicting payload accepted")
	}
}
