package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"ffmpeg-service/internal/ffmpeg"
	"ffmpeg-service/internal/storage"
)

const (
	maxArgsCount = 256
	maxArgsBytes = 64 * 1024
)

type executeRequest struct {
	Args           []string `json:"args"`
	OutputName     string   `json:"output_name,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

type outputEvent struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Size        int64      `json:"size"`
	ContentType string     `json:"content_type"`
	URL         string     `json:"url"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

type event struct {
	Type       string        `json:"type"`
	JobID      string        `json:"job_id,omitempty"`
	Stream     string        `json:"stream,omitempty"`
	Line       string        `json:"line,omitempty"`
	ExitCode   *int          `json:"exit_code,omitempty"`
	DurationMS int64         `json:"duration_ms,omitempty"`
	Error      string        `json:"error,omitempty"`
	Outputs    []outputEvent `json:"outputs,omitempty"`
}

func (s *Server) handleExecute(c echo.Context) error {
	req := c.Request()
	req.Body = http.MaxBytesReader(c.Response(), req.Body, 1<<20)
	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()

	var body executeRequest
	if err := dec.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return writeError(c, http.StatusRequestEntityTooLarge, "request body too large")
		}
		return writeError(c, http.StatusBadRequest, "invalid JSON body: "+err.Error())
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return writeError(c, http.StatusBadRequest, "request body must contain a single JSON object")
	}
	if err := validateExecuteRequest(&body, s.cfg.MaxTimeout); err != nil {
		return writeError(c, http.StatusBadRequest, err.Error())
	}

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		c.Response().Header().Set("Retry-After", "1")
		return writeError(c, http.StatusTooManyRequests, "too many concurrent jobs")
	}

	timeout := s.cfg.DefaultTimeout
	if body.TimeoutSeconds > 0 {
		timeout = time.Duration(body.TimeoutSeconds) * time.Second
	}
	ctx, cancel := context.WithTimeout(req.Context(), timeout)
	defer cancel()

	res := c.Response()
	res.Header().Set(echo.HeaderContentType, "application/x-ndjson")
	res.Header().Set("Cache-Control", "no-store")
	res.Header().Set("X-Accel-Buffering", "no")
	res.WriteHeader(http.StatusOK)

	jobID := randomID()
	out := newStream(c)
	out.send(event{Type: "start", JobID: jobID})

	result, err := s.runner.Run(ctx, body.Args, body.OutputName, func(stream, line string) {
		out.send(event{Type: "log", JobID: jobID, Stream: stream, Line: line})
	})
	if result.WorkDir != "" {
		defer os.RemoveAll(result.WorkDir)
	}

	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			out.send(event{Type: "error", JobID: jobID, Error: fmt.Sprintf("job timed out after %s", timeout)})
			return nil
		}
		if errors.Is(err, ffmpeg.ErrOutputMissing) {
			out.send(event{Type: "error", JobID: jobID, Error: err.Error()})
			return nil
		}
		exitCode := result.ExitCode
		out.send(event{
			Type:       "done",
			JobID:      jobID,
			ExitCode:   &exitCode,
			DurationMS: result.Duration.Milliseconds(),
			Error:      err.Error(),
		})
		return nil
	}

	file, err := os.Open(result.OutputPath)
	if err != nil {
		s.log.Error("open ffmpeg output", "err", err)
		out.send(event{Type: "error", JobID: jobID, Error: "failed to read ffmpeg output"})
		return nil
	}
	defer file.Close()

	putCtx, putCancel := context.WithTimeout(context.WithoutCancel(req.Context()), s.cfg.StoragePutTimeout)
	defer putCancel()
	stored, err := s.storage.Put(putCtx, randomID(), result.OutputName, file)
	if err != nil {
		s.log.Error("store output", "err", err)
		out.send(event{Type: "error", JobID: jobID, Error: "failed to store output"})
		return nil
	}

	output := outputEvent{
		ID:          stored.ID,
		Name:        stored.Name,
		Size:        stored.Size,
		ContentType: stored.ContentType,
		URL:         "/v1/files/" + stored.ID,
	}
	if presigner, ok := s.storage.(storage.Presigner); ok {
		presignedURL, expiresAt, err := presigner.Presign(context.WithoutCancel(req.Context()), stored.ID, s.cfg.S3.PresignTTL)
		if err != nil {
			s.log.Warn("presign output", "id", stored.ID, "err", err)
		} else {
			output.URL = presignedURL
			output.ExpiresAt = &expiresAt
		}
	}

	exitCode := result.ExitCode
	out.send(event{
		Type:       "done",
		JobID:      jobID,
		ExitCode:   &exitCode,
		DurationMS: result.Duration.Milliseconds(),
		Outputs:    []outputEvent{output},
	})
	return nil
}

func validateExecuteRequest(req *executeRequest, maxTimeout time.Duration) error {
	if len(req.Args) == 0 {
		return errors.New("args must not be empty")
	}
	if len(req.Args) > maxArgsCount {
		return fmt.Errorf("args must contain at most %d entries", maxArgsCount)
	}

	total := 0
	hasOutput := false
	for _, arg := range req.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("args must not contain NUL bytes")
		}
		total += len(arg)
		if strings.Contains(arg, "{{output}}") {
			hasOutput = true
		}
	}
	if total > maxArgsBytes {
		return fmt.Errorf("args must be at most %d bytes", maxArgsBytes)
	}
	if !hasOutput {
		return errors.New("args must contain the {{output}} placeholder")
	}
	if err := validateOutputName(req.OutputName); err != nil {
		return err
	}
	if req.TimeoutSeconds < 0 {
		return errors.New("timeout_seconds must be positive")
	}
	if req.TimeoutSeconds > 0 && int64(req.TimeoutSeconds) > int64(maxTimeout/time.Second) {
		return fmt.Errorf("timeout_seconds must be at most %d", int64(maxTimeout/time.Second))
	}
	return nil
}

func validateOutputName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("output_name is required and must include a file extension, e.g. output.mp4")
	}
	safe := ffmpeg.SanitizeOutputName(name)
	ext := filepath.Ext(safe)
	if ext == "" || ext == "." || strings.TrimSuffix(safe, ext) == "" {
		return errors.New("output_name must include a file extension, e.g. output.mp4")
	}
	return nil
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}
