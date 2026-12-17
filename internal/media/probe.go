package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"strata/internal/domain"
)

var (
	ErrUnplayable       = errors.New("no decodable video frame")
	ErrProbeUnavailable = errors.New("video decoder unavailable")
	probes              = make(chan struct{}, 2)
)

// ProbeVideo verifies a real first frame. Only allow local files and the
// expected demuxer. Attached cover art cannot count as a video track.
func (l *Local) ProbeVideo(ctx context.Context, owner int64, path string) error {
	root, rel, _, err := l.mediaFile(owner, path)
	if err != nil {
		if os.IsNotExist(err) {
			return domain.ErrNotFound
		}
		return err
	}
	defer root.Close()
	format := map[string]string{".webm": "matroska", ".mp4": "mov", ".mov": "mov", ".ogg": "ogg"}[strings.ToLower(filepath.Ext(rel))]
	if format == "" {
		return ErrUnplayable
	}
	select {
	case probes <- struct{}{}:
		defer func() { <-probes }()
	default:
		return ErrProbeUnavailable
	}
	child, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file",
		"-f", format, "-threads", "1", "-max_pixels", "33554432", "-i", filepath.Join(l.Root, rel),
		"-map", "0:V:0", "-frames:v", "1", "-abort_on", "empty_output", "-f", "null", "-")
	// No database or broker credentials are needed by the child.
	cmd.Env = []string{"LANG=C"}
	if err = cmd.Run(); err != nil {
		var exit *exec.ExitError
		if child.Err() != nil || !errors.As(err, &exit) {
			return ErrProbeUnavailable
		}
		return ErrUnplayable
	}
	return nil
}
