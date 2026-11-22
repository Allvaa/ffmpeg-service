package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

const testID = "0123456789abcdef0123456789abcdef"

func TestLocalPutOpen(t *testing.T) {
	st, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("hello world")
	meta, err := st.Put(context.Background(), testID, "clip.mp3", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if meta.Name != "clip.mp3" {
		t.Errorf("name = %q", meta.Name)
	}
	if meta.Size != int64(len(data)) {
		t.Errorf("size = %d", meta.Size)
	}
	if meta.ContentType != "audio/mpeg" {
		t.Errorf("content type = %q", meta.ContentType)
	}

	rc, got, err := st.Open(context.Background(), testID)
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
	if !got.CreatedAt.Equal(meta.CreatedAt) {
		t.Errorf("created at mismatch")
	}
}

func TestLocalInvalidID(t *testing.T) {
	st, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Put(context.Background(), "../escape", "x.mp3", bytes.NewReader(nil))
	if !errors.Is(err, ErrInvalidID) {
		t.Fatalf("expected ErrInvalidID, got %v", err)
	}
}

func TestLocalNotFound(t *testing.T) {
	st, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.Open(context.Background(), "0123456789abcdef")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
