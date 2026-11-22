package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"ffmpeg-service/internal/storage"
)

func (s *Server) handleFile(c echo.Context) error {
	id := c.Param("id")
	ctx := c.Request().Context()

	if presigner, ok := s.storage.(storage.Presigner); ok {
		meta := storage.File{ID: id}
		if statter, ok := s.storage.(storage.Statter); ok {
			found, err := statter.Stat(ctx, id)
			if err != nil {
				return s.writeFileError(c, id, err)
			}
			meta = found
		}

		url, expiresAt, err := presigner.Presign(ctx, id, s.cfg.S3.PresignTTL)
		if err != nil {
			if errors.Is(err, storage.ErrInvalidID) {
				return writeError(c, http.StatusBadRequest, "invalid file id")
			}
			s.log.Error("presign file", "id", id, "err", err)
			return writeError(c, http.StatusInternalServerError, "failed to presign file")
		}

		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, outputEvent{
			ID:          meta.ID,
			Name:        meta.Name,
			Size:        meta.Size,
			ContentType: meta.ContentType,
			URL:         url,
			ExpiresAt:   &expiresAt,
		})
	}

	rc, meta, err := s.storage.Open(ctx, id)
	if err != nil {
		return s.writeFileError(c, id, err)
	}
	defer rc.Close()

	res := c.Response()
	res.Header().Set(echo.HeaderContentType, meta.ContentType)
	res.Header().Set(echo.HeaderContentDisposition, `attachment; filename="`+sanitizeHeaderFilename(meta.Name)+`"`)
	res.Header().Set("Cache-Control", "no-store")

	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(res, c.Request(), meta.Name, meta.CreatedAt, rs)
		return nil
	}

	res.Header().Set(echo.HeaderContentLength, strconv.FormatInt(meta.Size, 10))
	res.WriteHeader(http.StatusOK)
	if _, err := io.Copy(res, rc); err != nil {
		s.log.Debug("copy file", "id", id, "err", err)
	}
	return nil
}

func (s *Server) writeFileError(c echo.Context, id string, err error) error {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return writeError(c, http.StatusNotFound, "file not found")
	case errors.Is(err, storage.ErrInvalidID):
		return writeError(c, http.StatusBadRequest, "invalid file id")
	default:
		s.log.Error("lookup file", "id", id, "err", err)
		return writeError(c, http.StatusInternalServerError, "failed to open file")
	}
}

func sanitizeHeaderFilename(name string) string {
	out := make([]rune, 0, len(name))
	for _, r := range name {
		if r == '"' || r == '\\' || r == '\n' || r == '\r' {
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return "download"
	}
	return string(out)
}
