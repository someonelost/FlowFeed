package domain

import "context"

// TargetOutboxRepository separates broker lanes without enlarging Repository.
// A claim must atomically lease at most limit eligible rows for exactly target.
// Implementations must honor context cancellation and the supplied lease owner.
type TargetOutboxRepository interface {
	ClaimOutboxTarget(context.Context, string, string, int, int64) ([]Event, error)
	AckOutbox(context.Context, string, string) error
	FailOutbox(context.Context, string, string, string, int64) error
}
