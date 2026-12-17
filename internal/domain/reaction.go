package domain

import "context"

// ReactionCommand is a durable receipt, not a claim that the fact or counters
// have already changed. Status is pending, applied, superseded or rejected.
type ReactionCommand struct {
	ID            string `json:"id"`
	UserID        int64  `json:"-"`
	VideoID       int64  `json:"video_id"`
	Kind          string `json:"kind"`
	Active        bool   `json:"active"`
	Version       int64  `json:"version"`
	Status        string `json:"status"`
	IntentChanged bool   `json:"intent_changed"`
	RequestedAt   int64  `json:"requested_at"`
	CompletedAt   int64  `json:"completed_at,omitempty"`
}

type ReactionRequests interface {
	AcceptReaction(context.Context, string, int64, int64, bool, string) (ReactionCommand, error)
	ReactionCommand(context.Context, int64, string) (ReactionCommand, error)
}
type ReactionCommands interface {
	ReactionRequests
	ApplyReactionCommand(context.Context, Event) error
}
