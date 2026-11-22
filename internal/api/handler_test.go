package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"ffmpeg-service/internal/api"
	"ffmpeg-service/internal/config"
	"ffmpeg-service/internal/ffmpeg"
	"ffmpeg-service/internal/storage"
)

func newTestServer(t *testing.T, apiKey string) *httptest.Server {
	t.Helper()
	st, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		APIKey:         apiKey,
		MaxConcurrency: 2,
		DefaultTimeout: 30 * time.Second,
		MaxTimeout:     60 * time.Second,
	}
	handler := api.New(api.Options{
		Config:  cfg,
		Storage: st,
		Runner:  ffmpeg.NewRunner("ffmpeg", t.TempDir()),
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestExecuteRequiresAPIKey(t *testing.T) {
	srv := newTestServer(t, "secret")

	resp, err := http.Post(srv.URL+"/v1/execute", "application/json",
		strings.NewReader(`{"args":["-version","{{output}}"]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestExecuteValidation(t *testing.T) {
	srv := newTestServer(t, "")

	cases := []string{
		`{"args":[]}`,
		`{"args":["-version"]}`,
		`{"args":["-version","{{output}}"],"unknown":1}`,
		`{"args":["-version","{{output}}"]}`,
		`{"args":["-version","{{output}}"],"output_name":""}`,
		`{"args":["-version","{{output}}"],"output_name":"noext"}`,
		`{"args":["-version","{{output}}"],"output_name":".mp4"}`,
		`{"args":["-version","{{output}}"],"output_name":"clip."}`,
		`{"args":["-version","{{output}}"],"output_name":"out.mp4","timeout_seconds":-1}`,
		`{"args":["-version","{{output}}"],"output_name":"out.mp4","timeout_seconds":3600}`,
	}
	for _, body := range cases {
		resp, err := http.Post(srv.URL+"/v1/execute", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %s: status = %d, want 400", body, resp.StatusCode)
		}
	}
}

func TestFileInvalidID(t *testing.T) {
	srv := newTestServer(t, "")
	resp, err := http.Get(srv.URL + "/v1/files/not-a-valid-id")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func TestFileNotFound(t *testing.T) {
	srv := newTestServer(t, "")
	resp, err := http.Get(srv.URL + "/v1/files/0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestExecuteStreamsAndServesOutput(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}

	srv := newTestServer(t, "secret")
	payload, err := json.Marshal(map[string]any{
		"args": []string{
			"-hide_banner",
			"-f", "lavfi",
			"-i", "sine=frequency=440:duration=1",
			"-y", "{{output}}",
		},
		"output_name": "tone.mp3",
	})
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/execute", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "secret")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "x-ndjson") {
		t.Errorf("content type = %q", ct)
	}

	var start, done map[string]any
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		var ev map[string]any
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatalf("invalid NDJSON %q: %v", line, err)
		}
		switch ev["type"] {
		case "start":
			start = ev
		case "done":
			done = ev
		case "error":
			t.Fatalf("unexpected error event: %v", ev)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if start == nil {
		t.Fatal("missing start event")
	}
	if done == nil {
		t.Fatal("missing done event")
	}
	if code, _ := done["exit_code"].(float64); code != 0 {
		t.Fatalf("exit code = %v", done["exit_code"])
	}

	outputs, ok := done["outputs"].([]any)
	if !ok || len(outputs) != 1 {
		t.Fatalf("outputs = %v", done["outputs"])
	}
	output, ok := outputs[0].(map[string]any)
	if !ok {
		t.Fatalf("output = %v", outputs[0])
	}
	url, _ := output["url"].(string)
	if url == "" {
		t.Fatal("missing output url")
	}

	req, err = http.NewRequest(http.MethodGet, srv.URL+url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", "secret")
	dl, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer dl.Body.Close()
	if dl.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d, want 200", dl.StatusCode)
	}
	body, err := io.ReadAll(dl.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 {
		t.Fatal("downloaded output is empty")
	}
}

type presignStorage struct{}

func (presignStorage) Put(ctx context.Context, id, name string, src io.Reader) (storage.File, error) {
	size, err := io.Copy(io.Discard, src)
	if err != nil {
		return storage.File{}, err
	}
	return storage.File{
		ID:          id,
		Name:        name,
		Size:        size,
		ContentType: "audio/mpeg",
		CreatedAt:   time.Now().UTC(),
	}, nil
}

func (presignStorage) Open(ctx context.Context, id string) (io.ReadCloser, storage.File, error) {
	return nil, storage.File{}, nil
}

func (presignStorage) Presign(ctx context.Context, id string, ttl time.Duration) (string, time.Time, error) {
	return "https://cdn.example.com/outputs/" + id + "?X-Amz-Signature=test", time.Now().Add(ttl).UTC(), nil
}

func (presignStorage) Stat(ctx context.Context, id string) (storage.File, error) {
	return storage.File{
		ID:          id,
		Name:        "tone.mp3",
		Size:        1234,
		ContentType: "audio/mpeg",
		CreatedAt:   time.Now().UTC(),
	}, nil
}

func TestFileReturnsSignedURL(t *testing.T) {
	cfg := &config.Config{
		S3: storage.S3Config{PresignTTL: 5 * time.Minute},
	}
	handler := api.New(api.Options{
		Config:  cfg,
		Storage: presignStorage{},
		Runner:  ffmpeg.NewRunner("ffmpeg", t.TempDir()),
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/files/0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("content type = %q", ct)
	}

	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	url, _ := body["url"].(string)
	if !strings.HasPrefix(url, "https://cdn.example.com/outputs/") {
		t.Fatalf("url = %q, want a presigned URL", url)
	}
	if body["expires_at"] == nil {
		t.Fatal("missing expires_at")
	}
	if body["name"] != "tone.mp3" {
		t.Errorf("name = %v", body["name"])
	}
}

func TestExecuteReturnsPresignedURL(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}

	cfg := &config.Config{
		MaxConcurrency:    1,
		DefaultTimeout:    30 * time.Second,
		MaxTimeout:        60 * time.Second,
		StoragePutTimeout: 30 * time.Second,
		S3:                storage.S3Config{PresignTTL: 5 * time.Minute},
	}
	handler := api.New(api.Options{
		Config:  cfg,
		Storage: presignStorage{},
		Runner:  ffmpeg.NewRunner("ffmpeg", t.TempDir()),
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	payload, err := json.Marshal(map[string]any{
		"args": []string{
			"-hide_banner",
			"-f", "lavfi",
			"-i", "sine=frequency=440:duration=1",
			"-y", "{{output}}",
		},
		"output_name": "tone.mp3",
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Post(srv.URL+"/v1/execute", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var done map[string]any
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var ev map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			t.Fatalf("invalid NDJSON %q: %v", scanner.Bytes(), err)
		}
		switch ev["type"] {
		case "done":
			done = ev
		case "error":
			t.Fatalf("unexpected error event: %v", ev)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if done == nil {
		t.Fatal("missing done event")
	}

	outputs, ok := done["outputs"].([]any)
	if !ok || len(outputs) != 1 {
		t.Fatalf("outputs = %v", done["outputs"])
	}
	output, ok := outputs[0].(map[string]any)
	if !ok {
		t.Fatalf("output = %v", outputs[0])
	}
	url, _ := output["url"].(string)
	if !strings.HasPrefix(url, "https://cdn.example.com/outputs/") {
		t.Fatalf("url = %q, want a presigned URL", url)
	}
	if output["expires_at"] == nil {
		t.Fatal("missing expires_at for presigned URL")
	}
}
