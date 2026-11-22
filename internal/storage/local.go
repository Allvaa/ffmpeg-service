package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var idPattern = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

type Local struct {
	dir string
}

func NewLocal(dir string) (*Local, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create storage directory: %w", err)
	}
	return &Local{dir: dir}, nil
}

func validateID(id string) error {
	if !idPattern.MatchString(id) {
		return ErrInvalidID
	}
	return nil
}

func (l *Local) paths(id string) (dataPath, metaPath string) {
	return filepath.Join(l.dir, id), filepath.Join(l.dir, id+".json")
}

func (l *Local) Put(ctx context.Context, id, name string, src io.Reader) (File, error) {
	if err := validateID(id); err != nil {
		return File{}, err
	}
	if err := ctx.Err(); err != nil {
		return File{}, err
	}

	dataPath, metaPath := l.paths(id)
	partPath := dataPath + ".part"

	f, err := os.Create(partPath)
	if err != nil {
		return File{}, fmt.Errorf("create output file: %w", err)
	}
	size, copyErr := io.Copy(f, src)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(partPath)
		return File{}, fmt.Errorf("write output file: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(partPath)
		return File{}, fmt.Errorf("close output file: %w", closeErr)
	}
	if err := os.Rename(partPath, dataPath); err != nil {
		_ = os.Remove(partPath)
		return File{}, fmt.Errorf("commit output file: %w", err)
	}

	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	meta := File{
		ID:          id,
		Name:        name,
		Size:        size,
		ContentType: contentType,
		CreatedAt:   time.Now().UTC(),
	}

	raw, err := json.Marshal(meta)
	if err != nil {
		_ = os.Remove(dataPath)
		return File{}, fmt.Errorf("encode metadata: %w", err)
	}
	tmpMeta := metaPath + ".part"
	if err := os.WriteFile(tmpMeta, raw, 0o644); err != nil {
		_ = os.Remove(dataPath)
		return File{}, fmt.Errorf("write metadata: %w", err)
	}
	if err := os.Rename(tmpMeta, metaPath); err != nil {
		_ = os.Remove(dataPath)
		_ = os.Remove(tmpMeta)
		return File{}, fmt.Errorf("commit metadata: %w", err)
	}
	return meta, nil
}

func (l *Local) Open(ctx context.Context, id string) (io.ReadCloser, File, error) {
	if err := validateID(id); err != nil {
		return nil, File{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, File{}, err
	}

	dataPath, metaPath := l.paths(id)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, File{}, ErrNotFound
		}
		return nil, File{}, fmt.Errorf("read metadata: %w", err)
	}

	var meta File
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, File{}, fmt.Errorf("decode metadata: %w", err)
	}

	f, err := os.Open(dataPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, File{}, ErrNotFound
		}
		return nil, File{}, fmt.Errorf("open output file: %w", err)
	}
	return f, meta, nil
}

func (l *Local) Stat(ctx context.Context, id string) (File, error) {
	if err := validateID(id); err != nil {
		return File{}, err
	}
	if err := ctx.Err(); err != nil {
		return File{}, err
	}

	dataPath, metaPath := l.paths(id)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, ErrNotFound
		}
		return File{}, fmt.Errorf("read metadata: %w", err)
	}

	var meta File
	if err := json.Unmarshal(raw, &meta); err != nil {
		return File{}, fmt.Errorf("decode metadata: %w", err)
	}
	if _, err := os.Stat(dataPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, ErrNotFound
		}
		return File{}, fmt.Errorf("stat output file: %w", err)
	}
	return meta, nil
}
