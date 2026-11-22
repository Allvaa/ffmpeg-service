package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"ffmpeg-service/internal/api"
	"ffmpeg-service/internal/config"
	"ffmpeg-service/internal/ffmpeg"
	"ffmpeg-service/internal/storage"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	loadDotEnv(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	st, err := storage.New(cfg.StorageDriver, cfg.StorageLocalDir, cfg.S3)
	if err != nil {
		logger.Error("initialize storage", "err", err)
		os.Exit(1)
	}
	if cfg.StorageDriver == "s3" {
		logger.Info("s3 storage configured",
			"bucket", cfg.S3.Bucket,
			"endpoint", cfg.S3.Endpoint,
			"public_endpoint", cfg.S3.PublicEndpoint,
			"prefix", cfg.S3.Prefix,
			"path_style", cfg.S3.UsePathStyle,
			"presign_ttl", cfg.S3.PresignTTL.String(),
		)
	}
	if cfg.APIKey == "" {
		logger.Warn("API_KEY is empty; API authentication is disabled")
	}

	handler := api.New(api.Options{
		Config:  cfg,
		Storage: st,
		Runner:  ffmpeg.NewRunner(cfg.FFmpegBin, cfg.TempRoot),
		Logger:  logger,
	})

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("server listening",
			"addr", cfg.Addr,
			"max_concurrency", cfg.MaxConcurrency,
			"default_timeout", cfg.DefaultTimeout.String(),
			"max_timeout", cfg.MaxTimeout.String(),
			"storage_driver", cfg.StorageDriver,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "err", err)
	}
}

func loadDotEnv(logger *slog.Logger) {
	switch os.Getenv("APP_ENV") {
	case "production", "prod":
		return
	}
	err := godotenv.Load()
	if err == nil {
		logger.Info("loaded .env")
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		logger.Warn("load .env", "err", err)
	}
}
