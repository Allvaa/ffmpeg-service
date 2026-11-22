package ffmpeg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
}

func TestSanitizeOutputName(t *testing.T) {
	cases := map[string]string{
		"out.mp3":        "out.mp3",
		"../../passwd":   "passwd",
		"":               "output",
		"/":              "output",
		"  a.mp4  ":      "a.mp4",
		`..\..\evil.exe`: "evil.exe",
	}
	for in, want := range cases {
		if got := SanitizeOutputName(in); got != want {
			t.Errorf("SanitizeOutputName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunMissingOutputPlaceholder(t *testing.T) {
	runner := NewRunner("ffmpeg", t.TempDir())
	_, err := runner.Run(context.Background(), []string{"-version"}, "", nil)
	if !errors.Is(err, ErrMissingOutputPlaceholder) {
		t.Fatalf("expected ErrMissingOutputPlaceholder, got %v", err)
	}
}

func TestRunProducesOutput(t *testing.T) {
	requireFFmpeg(t)
	runner := NewRunner("ffmpeg", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var mu sync.Mutex
	var logs int
	result, err := runner.Run(ctx, []string{
		"-hide_banner",
		"-f", "lavfi",
		"-i", "sine=frequency=440:duration=1",
		"-y", "{{output}}",
	}, "tone.mp3", func(stream, line string) {
		mu.Lock()
		logs++
		mu.Unlock()
	})
	if result.WorkDir != "" {
		defer os.RemoveAll(result.WorkDir)
	}
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	info, err := os.Stat(result.OutputPath)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("output is empty")
	}
	if result.ExitCode != 0 {
		t.Errorf("exit code = %d", result.ExitCode)
	}
}

func TestRunWithRelativeTempRoot(t *testing.T) {
	requireFFmpeg(t)

	parent := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relativeRoot, err := filepath.Rel(cwd, parent)
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner("ffmpeg", relativeRoot)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, err := runner.Run(ctx, []string{
		"-hide_banner",
		"-f", "lavfi",
		"-i", "sine=frequency=440:duration=1",
		"-y", "{{output}}",
	}, "tone.mp3", nil)
	if result.WorkDir != "" {
		defer os.RemoveAll(result.WorkDir)
	}
	if err != nil {
		t.Fatalf("run with relative temp root: %v", err)
	}
	if !filepath.IsAbs(result.OutputPath) {
		t.Errorf("output path is not absolute: %q", result.OutputPath)
	}
	if !filepath.IsAbs(result.WorkDir) {
		t.Errorf("work dir is not absolute: %q", result.WorkDir)
	}
	info, err := os.Stat(result.OutputPath)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("output is empty")
	}
}

func TestRunNonZeroExit(t *testing.T) {
	requireFFmpeg(t)
	runner := NewRunner("ffmpeg", t.TempDir())
	result, err := runner.Run(context.Background(), []string{
		"-i", "file-does-not-exist.mp4", "-y", "{{output}}",
	}, "out.mp3", nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if result.ExitCode == 0 {
		t.Errorf("expected non-zero exit code")
	}
	if result.WorkDir != "" {
		t.Errorf("work dir should be cleaned on error")
	}
}

func TestRunTimeout(t *testing.T) {
	requireFFmpeg(t)
	runner := NewRunner("ffmpeg", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err := runner.Run(ctx, []string{
		"-hide_banner",
		"-f", "lavfi",
		"-i", "testsrc=duration=30:size=1280x720:rate=30",
		"-c:v", "mpeg4",
		"-y", "{{output}}",
	}, "out.mp4", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
