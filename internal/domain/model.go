package domain

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrConflict        = errors.New("conflict")
	ErrForbidden       = errors.New("forbidden")
	ErrUnauthorized    = errors.New("unauthorized")
	ErrInvalid         = errors.New("invalid input")
	ErrInvalidUsername = fmt.Errorf("%w: username must be 3-32 lowercase ASCII letters, digits or underscores", ErrInvalid)
	ErrExpired         = errors.New("expired cursor")
)

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Bio          string `json:"bio"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
	CreatedAt    int64  `json:"created_at"`
}
type Session struct {
	TokenHash string
	UserID    int64
	ExpiresAt int64
}
type Video struct {
	ID          int64  `json:"id"`
	AuthorID    int64  `json:"author_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	MediaPath   string `json:"media_path"`
	CoverPath   string `json:"cover_path"`
	Status      string `json:"status"`
	PublishedAt int64  `json:"published_at"`
	CreatedAt   int64  `json:"created_at"`
}
type Cursor struct {
	Time int64 `json:"t"`
	ID   int64 `json:"i"`
}
type VideoQuery struct {
	Before    Cursor
	Limit     int
	AuthorIDs []int64
	AuthorID  int64
	ViewerID  int64
	Favorites bool
}
type Counts struct {
	Likes     int64 `json:"likes"`
	Favorites int64 `json:"favorites"`
	Comments  int64 `json:"comments"`
	Views     int64 `json:"views"`
}
type Reaction struct {
	Liked     bool `json:"liked"`
	Favorited bool `json:"favorited"`
	Following bool `json:"following"`
}
type Card struct {
	Video    Video    `json:"video"`
	Author   User     `json:"author"`
	Counts   Counts   `json:"counts"`
	Reaction Reaction `json:"reaction"`
}
type Page struct {
	Items      []Card `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}
type Comment struct {
	RequestID string `json:"-"`
	ID        int64  `json:"id"`
	VideoID   int64  `json:"video_id"`
	AuthorID  int64  `json:"author_id"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}
type Notification struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	ActorID   int64  `json:"actor_id"`
	VideoID   int64  `json:"video_id"`
	Kind      string `json:"kind"`
	Read      bool   `json:"read"`
	CreatedAt int64  `json:"created_at"`
}
type EventData struct {
	VideoID     int64  `json:"video_id,omitempty"`
	AuthorID    int64  `json:"author_id,omitempty"`
	ActorID     int64  `json:"actor_id,omitempty"`
	TargetID    int64  `json:"target_id,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Delta       int64  `json:"delta,omitempty"`
	Active      bool   `json:"active,omitempty"`
	PublishedAt int64  `json:"published_at,omitempty"`
	AfterID     int64  `json:"after_id,omitempty"`
	Duration    int64  `json:"duration,omitempty"`
}
type Event struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Target     string    `json:"target"`
	Data       EventData `json:"data"`
	OccurredAt int64     `json:"occurred_at"`
	Attempts   int       `json:"attempts"`
}
type Behavior struct {
	ID         string `json:"id"`
	VideoID    int64  `json:"video_id"`
	ActorID    int64  `json:"actor_id"`
	Kind       string `json:"kind"`
	Duration   int64  `json:"duration_ms"`
	OccurredAt int64  `json:"occurred_at"`
}
type InboxItem struct {
	UserID      int64
	VideoID     int64
	AuthorID    int64
	PublishedAt int64
}
type Score struct {
	VideoID int64   `json:"video_id"`
	Score   float64 `json:"score"`
}

func NowMS() int64 { return time.Now().UTC().UnixMilli() }
