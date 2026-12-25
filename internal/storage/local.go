package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type LocalStorage struct {
	basePath string
}

func NewLocalStorage(basePath string) *LocalStorage {
	return &LocalStorage{basePath: basePath}
}

func (l *LocalStorage) BasePath() string {
	return l.basePath
}

func (l *LocalStorage) Usage() (int64, int, error) {
	var bytes int64
	var files int
	err := filepath.Walk(l.basePath, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		bytes += info.Size()
		files++
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return 0, 0, err
	}
	return bytes, files, nil
}

func (l *LocalStorage) Clear() error {
	if err := os.RemoveAll(l.basePath); err != nil {
		return err
	}
	return os.MkdirAll(l.basePath, 0o755)
}

func (l *LocalStorage) Save(_ context.Context, id string, data io.Reader, uploadType string) (string, error) {
	folder, err := localFolder(uploadType)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(l.basePath, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, id)
	out, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, data); err != nil {
		return "", err
	}
	return "local://" + folder + "/" + id, nil
}

func (l *LocalStorage) AwsS3DeleteDocumt(_ context.Context, storedPath string) error {
	path, err := l.resolve(storedPath)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (l *LocalStorage) resolve(storedPath string) (string, error) {
	trimmed := strings.TrimPrefix(storedPath, "local://")
	if trimmed == storedPath || strings.Contains(trimmed, "..") {
		return "", fmt.Errorf("invalid local storage path")
	}
	return filepath.Join(l.basePath, filepath.FromSlash(trimmed)), nil
}

func localFolder(uploadType string) (string, error) {
	switch uploadType {
	case "document":
		return "documents", nil
	case "resume_analysis":
		return "resume_analysis", nil
	default:
		return "", fmt.Errorf("invalid type: %s", uploadType)
	}
}
