package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"flowfeed/internal/domain"
)

func (s *Service) Register(ctx context.Context, username, password, displayName string) (domain.User, error) {
	if !validUsername(username) {
		return domain.User{}, domain.ErrInvalidUsername
	}
	if len(password) < 10 || len(password) > 128 {
		return domain.User{}, invalid("password must be 10-128 bytes")
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	if !validText(displayName, 1, 64, false) {
		return domain.User{}, invalid("display_name")
	}
	if err := ctx.Err(); err != nil {
		return domain.User{}, err
	}
	hash, err := hashPassword(password, s.iterations)
	if err != nil {
		return domain.User{}, err
	}
	u, err := s.repo.CreateUser(ctx, domain.User{
		Username: username, DisplayName: displayName, PasswordHash: hash,
		Role: "user", CreatedAt: s.now().UTC().UnixMilli(),
	})
	if err != nil {
		return domain.User{}, err
	}
	return publicUser(u), nil
}

func (s *Service) Login(ctx context.Context, username, password string) (string, domain.User, error) {
	if !validUsername(username) || len(password) < 10 || len(password) > 128 {
		return "", domain.User{}, domain.ErrUnauthorized
	}
	u, err := s.repo.UserByName(ctx, username)
	if errors.Is(err, domain.ErrNotFound) {
		// Equal-cost derivation for an unknown username reduces timing-based
		// account enumeration. Login rate limiting remains an HTTP concern.
		verifyPassword(encodePassword(s.iterations, make([]byte, passwordSaltSize), make([]byte, passwordKeySize)), password)
		return "", domain.User{}, domain.ErrUnauthorized
	}
	if err != nil {
		return "", domain.User{}, err
	}
	if !verifyPassword(u.PasswordHash, password) {
		return "", domain.User{}, domain.ErrUnauthorized
	}
	if err := ctx.Err(); err != nil {
		return "", domain.User{}, err
	}
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", domain.User{}, fmt.Errorf("session token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(bytes)
	session := domain.Session{
		TokenHash: tokenHash(token), UserID: u.ID, ExpiresAt: s.now().Add(s.ttl).UTC().UnixMilli(),
	}
	if accounts, ok := s.repo.(domain.AccountRepository); ok {
		err = accounts.SaveSessionIfPassword(ctx, session, u.PasswordHash)
	} else {
		err = s.repo.SaveSession(ctx, session)
	}
	if err != nil {
		return "", domain.User{}, err
	}
	return token, publicUser(u), nil
}

func (s *Service) Authenticate(ctx context.Context, token string) (domain.User, error) {
	if !validToken(token) {
		return domain.User{}, domain.ErrUnauthorized
	}
	session, err := s.repo.Session(ctx, tokenHash(token))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.User{}, err
	}
	if session.UserID <= 0 || session.ExpiresAt <= s.now().UTC().UnixMilli() {
		return domain.User{}, domain.ErrUnauthorized
	}
	u, err := s.repo.User(ctx, session.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.User{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.User{}, err
	}
	return publicUser(u), nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	if !validToken(token) {
		return domain.ErrUnauthorized
	}
	return s.repo.DeleteSession(ctx, tokenHash(token))
}

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func validToken(token string) bool {
	if len(token) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == token
}

func (s *Service) UpdateProfile(ctx context.Context, actor int64, displayName, bio string) (domain.User, error) {
	if err := checkActor(actor); err != nil {
		return domain.User{}, err
	}
	displayName, bio = strings.TrimSpace(displayName), strings.TrimSpace(bio)
	if !validText(displayName, 1, 64, false) || !validText(bio, 0, 500, true) {
		return domain.User{}, invalid("profile")
	}
	if err := s.repo.UpdateProfile(ctx, actor, displayName, bio); err != nil {
		return domain.User{}, err
	}
	u, err := s.repo.User(ctx, actor)
	return publicUser(u), err
}
