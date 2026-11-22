package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"ffmpeg-service/internal/storage"
)

type Config struct {
	Addr              string
	APIKey            string
	FFmpegBin         string
	MaxConcurrency    int
	DefaultTimeout    time.Duration
	MaxTimeout        time.Duration
	TempRoot          string
	StorageDriver     string
	StorageLocalDir   string
	StoragePutTimeout time.Duration
	S3                storage.S3Config
}

func Load() (*Config, error) {
	maxConcurrency, err := envInt("MAX_CONCURRENCY", 2)
	if err != nil {
		return nil, err
	}
	defaultTimeout, err := envDuration("DEFAULT_TIMEOUT", "5m")
	if err != nil {
		return nil, err
	}
	maxTimeout, err := envDuration("MAX_TIMEOUT", "15m")
	if err != nil {
		return nil, err
	}
	storagePutTimeout, err := envDuration("STORAGE_PUT_TIMEOUT", "15m")
	if err != nil {
		return nil, err
	}
	presignTTL, err := envDuration("S3_PRESIGN_TTL", "15m")
	if err != nil {
		return nil, err
	}
	s3Endpoint := os.Getenv("S3_ENDPOINT")
	usePathStyle, err := envBool("S3_USE_PATH_STYLE", s3Endpoint != "")
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		Addr:              env("ADDR", ":8080"),
		APIKey:            os.Getenv("API_KEY"),
		FFmpegBin:         env("FFMPEG_BIN", "ffmpeg"),
		MaxConcurrency:    maxConcurrency,
		DefaultTimeout:    defaultTimeout,
		MaxTimeout:        maxTimeout,
		TempRoot:          env("TEMP_ROOT", filepath.Join(os.TempDir(), "ffmpeg-service")),
		StorageDriver:     env("STORAGE_DRIVER", "local"),
		StorageLocalDir:   env("STORAGE_LOCAL_DIR", "./data"),
		StoragePutTimeout: storagePutTimeout,
		S3: storage.S3Config{
			Endpoint:       s3Endpoint,
			PublicEndpoint: os.Getenv("S3_PUBLIC_ENDPOINT"),
			Bucket:         os.Getenv("S3_BUCKET"),
			Region:         os.Getenv("S3_REGION"),
			AccessKey:      os.Getenv("S3_ACCESS_KEY"),
			SecretKey:      os.Getenv("S3_SECRET_KEY"),
			Prefix:         os.Getenv("S3_PREFIX"),
			UsePathStyle:   usePathStyle,
			PresignTTL:     presignTTL,
		},
	}

	if cfg.MaxConcurrency < 1 {
		return nil, fmt.Errorf("MAX_CONCURRENCY must be >= 1")
	}
	if cfg.DefaultTimeout <= 0 {
		return nil, fmt.Errorf("DEFAULT_TIMEOUT must be positive")
	}
	if cfg.MaxTimeout < cfg.DefaultTimeout {
		return nil, fmt.Errorf("MAX_TIMEOUT must be >= DEFAULT_TIMEOUT")
	}
	if cfg.StoragePutTimeout <= 0 {
		return nil, fmt.Errorf("STORAGE_PUT_TIMEOUT must be positive")
	}
	if presignTTL <= 0 || presignTTL > 7*24*time.Hour {
		return nil, fmt.Errorf("S3_PRESIGN_TTL must be between 1s and 168h")
	}
	switch cfg.StorageDriver {
	case "local", "s3":
	default:
		return nil, fmt.Errorf("STORAGE_DRIVER must be either local or s3")
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return n, nil
}

func envBool(key string, fallback bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", key, err)
	}
	return b, nil
}

func envDuration(key, fallback string) (time.Duration, error) {
	v := env(key, fallback)
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 30s or 5m: %w", key, err)
	}
	return d, nil
}
