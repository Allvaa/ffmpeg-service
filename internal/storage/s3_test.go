package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestS3PutOpen(t *testing.T) {
	const bucket = "bucket"
	var mu sync.Mutex
	objects := map[string][]byte{}
	headers := map[string]http.Header{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/"+bucket+"/")
		mu.Lock()
		defer mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read upload body: %v", err)
				return
			}
			objects[key] = body
			headers[key] = r.Header.Clone()
			w.Header().Set("ETag", `"etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			body, ok := objects[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>not found</Message></Error>`)
				return
			}
			h := headers[key]
			w.Header().Set("Content-Type", h.Get("Content-Type"))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			if v := h.Get("X-Amz-Meta-Name"); v != "" {
				w.Header().Set("X-Amz-Meta-Name", v)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
		case http.MethodHead:
			body, ok := objects[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				return
			}
			h := headers[key]
			w.Header().Set("Content-Type", h.Get("Content-Type"))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			if v := h.Get("X-Amz-Meta-Name"); v != "" {
				w.Header().Set("X-Amz-Meta-Name", v)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	st, err := NewS3(context.Background(), S3Config{
		Endpoint:     srv.URL,
		Bucket:       bucket,
		Region:       "us-east-1",
		AccessKey:    "access",
		SecretKey:    "secret",
		Prefix:       "outputs/",
		UsePathStyle: true,
	})
	if err != nil {
		t.Fatalf("new s3: %v", err)
	}

	ctx := context.Background()
	data := []byte("hello s3")
	meta, err := st.Put(ctx, testID, "clip.mp3", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if meta.Size != int64(len(data)) {
		t.Errorf("size = %d", meta.Size)
	}
	if meta.ContentType != "audio/mpeg" {
		t.Errorf("content type = %q", meta.ContentType)
	}
	if meta.ID != "clip.mp3" {
		t.Errorf("id = %q, want output name", meta.ID)
	}

	mu.Lock()
	stored, ok := objects["outputs/clip.mp3"]
	mu.Unlock()
	if !ok {
		t.Fatalf("object under output_name key was not stored: %v", keys(objects))
	}
	if !bytes.Equal(stored, data) {
		t.Errorf("stored body = %q", stored)
	}

	rc, got, err := st.Open(ctx, "clip.mp3")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer rc.Close()

	body, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(body, data) {
		t.Errorf("body = %q", body)
	}
	if got.Name != "clip.mp3" {
		t.Errorf("name = %q", got.Name)
	}
	if got.ContentType != "audio/mpeg" {
		t.Errorf("content type = %q", got.ContentType)
	}
	if got.Size != int64(len(data)) {
		t.Errorf("size = %d", got.Size)
	}

	stat, err := st.Stat(ctx, "clip.mp3")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if stat.Name != "clip.mp3" || stat.Size != int64(len(data)) || stat.ContentType != "audio/mpeg" {
		t.Errorf("stat = %+v", stat)
	}

	_, err = st.Stat(ctx, "ffffffffffffffff")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound from stat, got %v", err)
	}

	_, _, err = st.Open(ctx, "ffffffffffffffff")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestS3RequiresBucket(t *testing.T) {
	_, err := NewS3(context.Background(), S3Config{})
	if err == nil {
		t.Fatal("expected an error when S3_BUCKET is empty")
	}
}

func TestS3RequiresCompleteCredentials(t *testing.T) {
	_, err := NewS3(context.Background(), S3Config{Bucket: "bucket", AccessKey: "only-access"})
	if err == nil {
		t.Fatal("expected an error for incomplete credentials")
	}
}

func TestNormalizeEndpoint(t *testing.T) {
	cases := map[string]string{
		"":                       "",
		"localhost:9000":         "http://localhost:9000",
		"https://s3.example.com": "https://s3.example.com",
		"  http://minio:9000  ":  "http://minio:9000",
	}
	for in, want := range cases {
		if got := normalizeEndpoint(in); got != want {
			t.Errorf("normalizeEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizePrefix(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"outputs":    "outputs/",
		"/outputs/":  "outputs/",
		"a/b":        "a/b/",
		"  padded  ": "padded/",
	}
	for in, want := range cases {
		if got := normalizePrefix(in); got != want {
			t.Errorf("normalizePrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReaderSizeRejectsStream(t *testing.T) {
	_, err := readerSize(io.NopCloser(strings.NewReader("x")))
	if err == nil {
		t.Fatal("expected an error for a non-seekable reader")
	}
}

func TestS3Presign(t *testing.T) {
	st, err := NewS3(context.Background(), S3Config{
		Endpoint:     "http://localhost:9000",
		Bucket:       "bucket",
		Region:       "us-east-1",
		AccessKey:    "access",
		SecretKey:    "secret",
		Prefix:       "outputs",
		PresignTTL:   5 * time.Minute,
		UsePathStyle: true,
	})
	if err != nil {
		t.Fatalf("new s3: %v", err)
	}

	rawURL, expiresAt, err := st.Presign(context.Background(), testID, 5*time.Minute)
	if err != nil {
		t.Fatalf("presign: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse presigned url: %v", err)
	}
	if parsed.Scheme != "http" || parsed.Host != "localhost:9000" {
		t.Errorf("presigned url = %q", rawURL)
	}
	if parsed.Path != "/bucket/outputs/"+testID {
		t.Errorf("presigned path = %q", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("X-Amz-Signature") == "" {
		t.Error("missing X-Amz-Signature")
	}
	if query.Get("X-Amz-Expires") != "300" {
		t.Errorf("X-Amz-Expires = %q", query.Get("X-Amz-Expires"))
	}
	if expiresAt.Before(time.Now()) {
		t.Errorf("expiresAt = %s is in the past", expiresAt)
	}
}

func TestS3PresignUsesPublicEndpoint(t *testing.T) {
	st, err := NewS3(context.Background(), S3Config{
		Endpoint:       "http://minio:9000",
		PublicEndpoint: "https://cdn.example.com",
		Bucket:         "bucket",
		Region:         "us-east-1",
		AccessKey:      "access",
		SecretKey:      "secret",
		Prefix:         "outputs",
		UsePathStyle:   true,
	})
	if err != nil {
		t.Fatalf("new s3: %v", err)
	}

	rawURL, _, err := st.Presign(context.Background(), testID, time.Minute)
	if err != nil {
		t.Fatalf("presign: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse presigned url: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "cdn.example.com" {
		t.Errorf("presigned url = %q", rawURL)
	}
	if parsed.Path != "/bucket/outputs/"+testID {
		t.Errorf("presigned path = %q", parsed.Path)
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
