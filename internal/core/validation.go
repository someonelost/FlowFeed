package core

import (
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func validUsername(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	for _, c := range []byte(s) {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func validText(s string, min, max int, multiline bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\r' || c == '\t')) {
			return false
		}
	}
	return true
}

// Media identifiers are canonical local paths produced by the upload API. The
// HTTP layer additionally checks that the file exists and sniffed its content.
func validMediaPath(actor int64, p string, cover bool) bool {
	prefix := "/media/" + strconv.FormatInt(actor, 10) + "/"
	if !strings.HasPrefix(p, prefix) || path.Clean(p) != p {
		return false
	}
	name := strings.TrimPrefix(p, prefix)
	if len(name) == 0 || len(name) > 128 || name[0] == '.' || strings.Contains(name, "..") {
		return false
	}
	for _, c := range []byte(name) {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	ext := strings.ToLower(path.Ext(name))
	if cover {
		return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp"
	}
	return ext == ".mp4" || ext == ".webm" || ext == ".ogg" || ext == ".mov"
}

func validBehaviorID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range []byte(id) {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}
