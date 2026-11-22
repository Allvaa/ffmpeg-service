package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

var (
	ErrNotFound  = errors.New("file not found")
	ErrInvalidID = errors.New("invalid file id")
)

type File struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	CreatedAt   time.Time `json:"created_at"`
}

type Storage interface {
	Put(ctx context.Context, id, name string, src io.Reader) (File, error)
	Open(ctx context.Context, id string) (io.ReadCloser, File, error)
}

type Statter interface {
	Stat(ctx context.Context, id string) (File, error)
}

// Presigner is implemented by storages that expose objects via a
// self-authenticating URL (e.g. an S3 presigned GET). Clients download
// directly from the provider; the API never proxies or re-streams the bytes.
type Presigner interface {
	Presign(ctx context.Context, id string, ttl time.Duration) (string, time.Time, error)
}

type S3Config struct {
	Endpoint       string
	PublicEndpoint string
	Bucket         string
	Region         string
	AccessKey      string
	SecretKey      string
	Prefix         string
	UsePathStyle   bool
	PresignTTL     time.Duration
}

func New(driver, localDir string, s3cfg S3Config) (Storage, error) {
	switch driver {
	case "local":
		return NewLocal(localDir)
	case "s3":
		return NewS3(context.Background(), s3cfg)
	default:
		return nil, fmt.Errorf("unknown storage driver %q", driver)
	}
}
