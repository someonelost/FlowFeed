package domain

import (
	"context"
	"errors"
)

var (
	ErrCurrentPassword    = errors.New("current password is incorrect")
	ErrAccountUnavailable = errors.New("account security is unavailable")
	ErrPasswordUnchanged  = errors.New("new password must differ")
)

// AccountSession never exposes a bearer token or its stored digest to clients.
type AccountSession struct {
	ID        string `json:"id"`
	ExpiresAt int64  `json:"expires_at"`
	Current   bool   `json:"current"`
}

// AccountRepository extends authentication without changing the feed repository.
// Password changes and all session creation serialize on the same user row.
type AccountRepository interface {
	SaveSessionIfPassword(context.Context, Session, string) error
	ChangePasswordAndRevoke(context.Context, int64, string, string) error
	AccountSessions(context.Context, int64, int64) ([]Session, error)
	RevokeAccountSessions(context.Context, int64, string) error
}
