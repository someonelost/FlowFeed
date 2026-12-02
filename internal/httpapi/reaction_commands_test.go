package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"flowfeed/internal/domain"
)

func (r *httpRepository) AcceptReaction(_ context.Context, kind string, actor, videoID int64, active bool, requestID string) (domain.ReactionCommand, error) {
	if requestID != "http-request" || actor != 7 || videoID != 42 {
		return domain.ReactionCommand{}, domain.ErrInvalid
	}
	return domain.ReactionCommand{ID: "reaction:7:http-request", UserID: actor, VideoID: videoID, Kind: kind, Active: active, Version: 3, Status: "pending", IntentChanged: true, RequestedAt: 1}, nil
}
func (r *httpRepository) ReactionCommand(_ context.Context, actor int64, id string) (domain.ReactionCommand, error) {
	if actor != 7 || id != "reaction:7:http-request" {
		return domain.ReactionCommand{}, domain.ErrNotFound
	}
	return domain.ReactionCommand{ID: id, UserID: actor, VideoID: 42, Kind: "like", Active: true, Version: 3, Status: "applied", RequestedAt: 1, CompletedAt: 2}, nil
}
func (r *httpRepository) ApplyReactionCommand(context.Context, domain.Event) error {
	panic("HTTP must not apply facts")
}

func TestReactionHTTPReturnsDurableAcceptanceAndOwnerStatus(t *testing.T) {
	_, h, _, token := testServer(t)
	response := request(h, "PUT", "/api/v1/videos/42/reactions/like", `{"active":true,"request_id":"http-request"}`, token, "", false)
	if response.Code != 202 {
		t.Fatalf("status %d body %s", response.Code, response.Body)
	}
	var receipt struct {
		Accepted bool                   `json:"accepted"`
		Command  domain.ReactionCommand `json:"command"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if !receipt.Accepted || receipt.Command.Status != "pending" || receipt.Command.Version != 3 || response.Header().Get("Location") != "/api/v1/reaction-commands/reaction:7:http-request" {
		t.Fatalf("receipt %+v location %s", receipt, response.Header().Get("Location"))
	}
	status := request(h, "GET", response.Header().Get("Location"), "", token, "", false)
	if status.Code != 200 {
		t.Fatalf("status %d %s", status.Code, status.Body)
	}
	if err := json.Unmarshal(status.Body.Bytes(), &receipt.Command); err != nil {
		t.Fatal(err)
	}
	if receipt.Command.Status != "applied" {
		t.Fatal(receipt.Command)
	}
	denied := request(h, "GET", response.Header().Get("Location"), "", "", "", false)
	if denied.Code != 401 {
		t.Fatalf("anonymous receipt %d", denied.Code)
	}
	for _, body := range []string{`{"active":true}`, `{"active":true,"request_id":"../bad"}`} {
		invalid := request(h, "PUT", "/api/v1/videos/42/reactions/like", body, token, "", false)
		if invalid.Code != 400 {
			t.Fatalf("invalid %d %s", invalid.Code, invalid.Body)
		}
	}
}
