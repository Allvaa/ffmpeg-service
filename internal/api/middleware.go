package api

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

func (s *Server) apiKeyValid(c echo.Context) bool {
	if s.cfg.APIKey == "" {
		return true
	}

	req := c.Request()
	key := req.Header.Get("X-API-Key")
	if key == "" {
		if v := req.Header.Get(echo.HeaderAuthorization); strings.HasPrefix(v, "Bearer ") {
			key = strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
		}
	}
	return subtle.ConstantTimeCompare([]byte(key), []byte(s.cfg.APIKey)) == 1
}

func (s *Server) unauthorized(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderWWWAuthenticate, "Bearer")
	return writeError(c, http.StatusUnauthorized, "invalid or missing API key")
}

func (s *Server) auth(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !s.apiKeyValid(c) {
			return s.unauthorized(c)
		}
		return next(c)
	}
}

func (s *Server) requestLogger(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		started := time.Now()
		err := next(c)
		if err != nil {
			c.Error(err)
		}

		res := c.Response()
		status := res.Status
		if status == 0 {
			status = http.StatusOK
		}
		req := c.Request()
		s.log.Info("request",
			"method", req.Method,
			"path", req.URL.Path,
			"status", status,
			"bytes", res.Size,
			"duration_ms", time.Since(started).Milliseconds(),
			"remote", req.RemoteAddr,
		)
		return nil
	}
}
