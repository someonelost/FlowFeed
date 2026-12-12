package media

import (
	"os"
	"path/filepath"
	"strconv"

	"flowfeed/internal/domain"
)

func (l *Local) MediaSize(owner int64, path string) (int64, error) {
	root, _, info, err := l.mediaFile(owner, path)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	return info.Size(), nil
}

func (l *Local) mediaFile(owner int64, path string) (_ *os.Root, _ string, _ os.FileInfo, err error) {
	p, ok := mediaRelativePath(owner, path)
	if !ok {
		return nil, "", nil, uploadInvalid("media path")
	}
	root, err := os.OpenRoot(l.Root)
	if err != nil {
		return nil, "", nil, err
	}
	defer func() {
		if err != nil {
			_ = root.Close()
		}
	}()
	info, err := root.Lstat(filepath.Dir(p))
	if err != nil {
		return nil, "", nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, "", nil, uploadInvalid("media path")
	}
	info, err = root.Lstat(p)
	if err != nil {
		return nil, "", nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, "", nil, uploadInvalid("media path")
	}
	return root, p, info, nil
}

func (l *Local) RemoveMedia(owner int64, path string) error {
	root, p, _, err := l.mediaFile(owner, path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(p)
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
			if file.IsDir() || file.Type()&os.ModeSymlink != 0 || !validMediaName(name) {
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
