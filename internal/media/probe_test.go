package media

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProbeVideoDecodesFrameAndRejectsHeaderOnly(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{"mp4", "webm"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "smoke", "testdata", "clip."+ext))
		if err != nil {
			t.Fatal(err)
		}
		path, err := l.Save(1, "video", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if err = l.ProbeVideo(t.Context(), 1, path); err != nil {
			t.Fatalf("valid %s: %v", ext, err)
		}
		bad, err := l.Save(1, "video", bytes.NewReader(b[:110]))
		if err != nil {
			t.Fatal(err)
		}
		if err = l.ProbeVideo(t.Context(), 1, bad); !errors.Is(err, ErrUnplayable) {
			t.Fatalf("broken %s: %v", ext, err)
		}
	}
}
