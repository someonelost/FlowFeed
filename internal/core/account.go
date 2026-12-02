package core

import (
	"context"

	"flowfeed/internal/domain"
)

func (s *Service) accountRepository() (domain.AccountRepository, error) {
	r, ok := s.repo.(domain.AccountRepository)
	if !ok {
		return nil, domain.ErrAccountUnavailable
	}
	return r, nil
}

func (s *Service) ChangePassword(ctx context.Context, actor int64, oldPassword, newPassword string) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if len(oldPassword) < 10 || len(oldPassword) > 128 {
		return domain.ErrCurrentPassword
	}
	if len(newPassword) < 10 || len(newPassword) > 128 {
		return invalid("password must be 10-128 bytes")
	}
	if oldPassword == newPassword {
		return domain.ErrPasswordUnchanged
	}
	r, err := s.accountRepository()
	if err != nil {
		return err
	}
	u, err := s.repo.User(ctx, actor)
	if err != nil {
		return err
	}
	if !verifyPassword(u.PasswordHash, oldPassword) {
		return domain.ErrCurrentPassword
	}
	hash, err := hashPassword(newPassword, s.iterations)
	if err != nil {
		return err
	}
	return r.ChangePasswordAndRevoke(ctx, actor, u.PasswordHash, hash)
}

func (s *Service) AccountSessions(ctx context.Context, actor int64, currentToken string) ([]domain.AccountSession, error) {
	if err := checkActor(actor); err != nil {
		return nil, err
	}
	if !validToken(currentToken) {
		return nil, domain.ErrUnauthorized
	}
	r, err := s.accountRepository()
	if err != nil {
		return nil, err
	}
	rows, err := r.AccountSessions(ctx, actor, s.now().UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	current := tokenHash(currentToken)
	result := make([]domain.AccountSession, 0, len(rows))
	for _, row := range rows {
		id := row.TokenHash
		if len(id) > 12 {
			id = id[:12]
		}
		result = append(result, domain.AccountSession{ID: id, ExpiresAt: row.ExpiresAt, Current: row.TokenHash == current})
	}
	return result, nil
}

func (s *Service) RevokeAccountSessions(ctx context.Context, actor int64, currentToken string, keepCurrent bool) error {
	if err := checkActor(actor); err != nil {
		return err
	}
	if !validToken(currentToken) {
		return domain.ErrUnauthorized
	}
	r, err := s.accountRepository()
	if err != nil {
		return err
	}
	keep := ""
	if keepCurrent {
		keep = tokenHash(currentToken)
	}
	return r.RevokeAccountSessions(ctx, actor, keep)
}
