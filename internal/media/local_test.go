package media

import (
	"bytes"
	"testing"
)

func TestOwnershipAndType(t *testing.T) {
	s, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(1, "video", bytes.NewBufferString("<script>alert(1)</script>")); err == nil {
		t.Fatal("html accepted")
	}
	if s.Exists(1, "/media/1/../../etc/passwd") {
		t.Fatal("traversal")
	}
	if s.Exists(1, "/media/2/file.mp4") {
		t.Fatal("other owner")
	}
}
