package mysql

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"flowfeed/internal/domain"
)

func retentionEvent() domain.Event {
	return domain.Event{ID: "maintenance-event-identity", Type: "behavior.recorded", Target: "kafka", OccurredAt: 1700000000000,
		Data: domain.EventData{VideoID: 81, AuthorID: 12, ActorID: 24, Kind: "watch", Duration: 23000, Delta: 1, PublishedAt: 1699999000000}}
}

func TestMaintenanceCompactionPreservesCanonicalIdentity(t *testing.T) {
	event := retentionEvent()
	event.Attempts = 7
	raw, err := json.MarshalIndent(event, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	compacted, ok := compactEventPayload(raw, event.ID, event.Target, event.Type, event.OccurredAt)
	if !ok || len(compacted) >= len(raw) || strings.Contains(string(compacted), "watch") {
		t.Fatalf("payload did not compact: %s", compacted)
	}
	event.Attempts = 0
	if !sameEventPayload(compacted, event) || !sameEventPayload(raw, event) {
		t.Fatal("formatting or delivery attempts changed immutable identity")
	}
	for _, change := range []func(*domain.Event){
		func(e *domain.Event) { e.ID += "-changed" },
		func(e *domain.Event) { e.Type = "other" },
		func(e *domain.Event) { e.Target = "rabbit" },
		func(e *domain.Event) { e.Data.Duration++ },
		func(e *domain.Event) { e.OccurredAt++ },
	} {
		changed := event
		change(&changed)
		if sameEventPayload(compacted, changed) {
			t.Fatalf("compacted event accepted changed payload: %+v", changed)
		}
	}
	for _, bad := range []string{
		`{"_flowfeed_compacted_event":2,"sha256":"` + canonicalEventDigest(event) + `"}`,
		`{"_flowfeed_compacted_event":1,"sha256":"not-a-hash"}`,
		`{"_flowfeed_compacted_event":1,"sha256":"` + canonicalEventDigest(event) + `","other":1}`,
	} {
		if sameEventPayload([]byte(bad), event) {
			t.Fatal("invalid digest marker accepted", bad)
		}
	}
}

func TestMaintenanceCompactionRefusesUnverifiableOrUnhelpfulPayloads(t *testing.T) {
	event := retentionEvent()
	raw, _ := eventJSON(event)
	for _, metadata := range []struct {
		id, target, kind string
		at               int64
	}{{"other", event.Target, event.Type, event.OccurredAt}, {event.ID, "rabbit", event.Type, event.OccurredAt}, {event.ID, event.Target, "other", event.OccurredAt}, {event.ID, event.Target, event.Type, event.OccurredAt + 1}} {
		if _, ok := compactEventPayload(raw, metadata.id, metadata.target, metadata.kind, metadata.at); ok {
			t.Fatal("payload metadata disagreement accepted", metadata)
		}
	}
	withUnknown := append(append([]byte(nil), raw[:len(raw)-1]...), []byte(`,"unrecognized":true}`)...)
	for _, payload := range [][]byte{[]byte(`not json`), []byte(`{}`), withUnknown, append(raw, []byte(` {}`)...)} {
		if _, ok := compactEventPayload(payload, event.ID, event.Target, event.Type, event.OccurredAt); ok {
			t.Fatal("unverifiable payload accepted", string(payload))
		}
	}
	short := domain.Event{ID: "a", Type: "b", Target: "rabbit", OccurredAt: 1}
	raw, _ = eventJSON(short)
	if _, ok := compactEventPayload(raw, short.ID, short.Target, short.Type, short.OccurredAt); ok {
		t.Fatal("compaction would increase payload size")
	}
}

func TestMaintenanceRejectsUnsafeBoundsBeforeContactingDatabase(t *testing.T) {
	now := time.UnixMilli(1700000000000)
	for _, options := range []MaintenanceOptions{
		{Retain: 47 * time.Hour}, {Retain: -1}, {BatchSize: -1}, {BatchSize: 1001}, {MaxBatches: -1}, {MaxBatches: 101}, {Now: time.UnixMilli(1000)},
	} {
		if _, err := new(Store).Maintain(t.Context(), options); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("unsafe options %+v: %v", options, err)
		}
	}
	defaults, err := (MaintenanceOptions{Now: now}).normalized()
	if err != nil || defaults.Apply || defaults.Retain != 7*24*time.Hour || defaults.BatchSize != 100 || defaults.MaxBatches != 1 {
		t.Fatalf("defaults %+v: %v", defaults, err)
	}
	if _, ok := deleteMaintenanceSpec("consumer_inbox"); ok {
		t.Fatal("idempotency evidence exposed for deletion")
	}
	if _, ok := deleteMaintenanceSpec("sessions; DROP TABLE users"); ok {
		t.Fatal("caller-provided SQL identifier accepted")
	}
}
