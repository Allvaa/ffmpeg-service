package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"

	"ffmpeg-service/internal/config"
	"ffmpeg-service/internal/ffmpeg"
	"ffmpeg-service/internal/storage"
)

type Options struct {
	Config  *config.Config
	Storage storage.Storage
	Runner  *ffmpeg.Runner
	Logger  *slog.Logger
}

type Server struct {
	cfg     *config.Config
	storage storage.Storage
	runner  *ffmpeg.Runner
	log     *slog.Logger
	sem     chan struct{}
}

type errorResponse struct {
	Error string `json:"error"`
}

func New(opts Options) http.Handler {
	cfg := *opts.Config
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = 1
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = 5 * time.Minute
	}
	if cfg.MaxTimeout < cfg.DefaultTimeout {
		cfg.MaxTimeout = cfg.DefaultTimeout
	}
	if cfg.StoragePutTimeout <= 0 {
		cfg.StoragePutTimeout = 15 * time.Minute
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	s := &Server{
		cfg:     &cfg,
		storage: opts.Storage,
		runner:  opts.Runner,
		log:     logger,
		sem:     make(chan struct{}, cfg.MaxConcurrency),
	}

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.Use(echomiddleware.Recover())
	e.Use(s.requestLogger)

	e.GET("/healthz", s.handleHealth)
	e.POST("/v1/execute", s.handleExecute, s.auth)
	e.GET("/v1/files/:id", s.handleFile, s.auth)

	return e
}

func (s *Server) handleHealth(c echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

func writeError(c echo.Context, code int, message string) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(code, errorResponse{Error: message})
}
