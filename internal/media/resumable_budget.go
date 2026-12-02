package media

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"flowfeed/internal/domain"
)

func (l *Local) MediaSize(owner int64, path string) (int64, error) {
	p, ok := l.path(owner, path)
	if !ok {
		return 0, uploadInvalid("media path")
	}
	info, err := os.Lstat(filepath.Dir(p))
	if err != nil {
		return 0, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0, uploadInvalid("media path")
	}
	info, err = os.Lstat(p)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, uploadInvalid("media path")
	}
	return info.Size(), nil
}

func (l *Local) RemoveMedia(owner int64, path string) error {
	_, err := l.MediaSize(owner, path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	p, _ := l.path(owner, path)
	return os.Remove(p)
}

func (l *Local) ExistingMedia() ([]domain.MediaAsset, error) {
	owners, err := os.ReadDir(l.Root)
	if err != nil {
		return nil, err
	}
	items := []domain.MediaAsset{}
	for _, entry := range owners {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		owner, err := strconv.ParseInt(entry.Name(), 10, 64)
		if err != nil || owner <= 0 || strconv.FormatInt(owner, 10) != entry.Name() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(l.Root, entry.Name()))
		if err != nil {
			return nil, err
		}
		for _, file := range entries {
			name := file.Name()
			if file.IsDir() || file.Type()&os.ModeSymlink != 0 || len(name) > 128 || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
				continue
			}
			safe := true
			for _, c := range name {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
					safe = false
					break
				}
			}
			if !safe {
				continue
			}
			switch strings.ToLower(filepath.Ext(name)) {
			case ".mp4", ".webm", ".jpg", ".jpeg", ".png", ".webp":
			default:
				continue
			}
			info, err := file.Info()
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if len(items) >= 100000 {
				return nil, uploadInvalid("existing media import limit")
			}
			items = append(items, domain.MediaAsset{Path: "/media/" + entry.Name() + "/" + name, UserID: owner, Size: info.Size(), CreatedAt: info.ModTime().UnixMilli()})
		}
	}
	return items, nil
}
