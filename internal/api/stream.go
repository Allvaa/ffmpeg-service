package api

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/labstack/echo/v4"
)

type stream struct {
	enc *json.Encoder
	rc  *http.ResponseController
	mu  sync.Mutex
}

func newStream(c echo.Context) *stream {
	res := c.Response()
	return &stream{
		enc: json.NewEncoder(res),
		rc:  http.NewResponseController(res.Writer),
	}
}

func (s *stream) send(ev event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enc.Encode(ev); err != nil {
		return
	}
	_ = s.rc.Flush()
}
