package domain

import (
	"context"
	"errors"
	"io"
)

const UploadChunkSize int64 = 4 << 20

var (
	ErrUploadExpired     = errors.New("upload session expired")
	ErrUploadQuota       = errors.New("upload quota exceeded")
	ErrUploadUnavailable = errors.New("resumable upload unavailable")
)

type UploadPart struct {
	Number int    `json:"number"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Upload struct {
	ID        string       `json:"id"`
	UserID    int64        `json:"user_id"`
	Filename  string       `json:"filename"`
	Kind      string       `json:"kind"`
	MIME      string       `json:"mime"`
	Size      int64        `json:"size"`
	SHA256    string       `json:"sha256"`
	ChunkSize int64        `json:"chunk_size"`
	PartCount int          `json:"part_count"`
	Status    string       `json:"status"`
	MediaPath string       `json:"media_path,omitempty"`
	CreatedAt int64        `json:"created_at"`
	ExpiresAt int64        `json:"expires_at"`
	Parts     []UploadPart `json:"received_parts"`
}

type UploadInput struct {
	Filename string `json:"filename"`
	Kind     string `json:"kind"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// MutateUpload holds the persistent session row lock while the bounded local
// file operation runs. Every upload writer must go through this contract.
type UploadRepository interface {
	CreateUpload(context.Context, Upload, func(Upload) bool) (Upload, error)
	Upload(context.Context, int64, string) (Upload, error)
	Uploads(context.Context, int64, int64) ([]Upload, error)
	MutateUpload(context.Context, int64, string, func(*Upload) error) (Upload, error)
	MutateUploadBudget(context.Context, int64, string, func(*Upload) error) (Upload, error)
	FinishUploadCleanup(context.Context, int64, string, UploadFiles) (bool, error)
	ExpiredUploads(context.Context, int64, int) ([]Upload, error)
	DeferUploadCleanup(context.Context, string, int64, int64) error
}

// A session's public result has a deterministic path. It may only be removed
// during session cleanup after the repository has fenced asset references.
type UploadFiles interface {
	MediaFiles
	Exists(int64, string) bool
	WriteUploadPart(context.Context, Upload, int, string, io.Reader) (UploadPart, error)
	CompleteUpload(context.Context, Upload) (string, error)
	UploadResultPath(Upload) (string, error)
	RemoveUploadParts(context.Context, Upload) error
}
