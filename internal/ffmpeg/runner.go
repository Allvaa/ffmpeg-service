package ffmpeg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	ErrEmptyArgs                = errors.New("args must not be empty")
	ErrMissingOutputPlaceholder = errors.New("args must contain the {{output}} placeholder")
	ErrOutputMissing            = errors.New("ffmpeg finished but the output file was not created")
)

type Result struct {
	WorkDir    string
	OutputPath string
	OutputName string
	ExitCode   int
	Duration   time.Duration
}

type LogFunc func(stream, line string)

type Runner struct {
	bin      string
	tempRoot string
}

func NewRunner(bin, tempRoot string) *Runner {
	if bin == "" {
		bin = "ffmpeg"
	}
	if tempRoot == "" {
		tempRoot = filepath.Join(os.TempDir(), "ffmpeg-service")
	}
	return &Runner{bin: bin, tempRoot: tempRoot}
}

func (r *Runner) Run(ctx context.Context, args []string, outputName string, onLog LogFunc) (Result, error) {
	if len(args) == 0 {
		return Result{}, ErrEmptyArgs
	}

	hasOutput := false
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return Result{}, errors.New("args must not contain NUL bytes")
		}
		if strings.Contains(arg, "{{output}}") {
			hasOutput = true
		}
	}
	if !hasOutput {
		return Result{}, ErrMissingOutputPlaceholder
	}

	tempRoot, err := filepath.Abs(r.tempRoot)
	if err != nil {
		return Result{}, fmt.Errorf("resolve temp root: %w", err)
	}
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		return Result{}, fmt.Errorf("create temp root: %w", err)
	}
	workDir, err := os.MkdirTemp(tempRoot, "job-")
	if err != nil {
		return Result{}, fmt.Errorf("create working directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(workDir) }

	name := SanitizeOutputName(outputName)
	outputPath := filepath.Join(workDir, name)
	resolved := make([]string, len(args))
	for i, arg := range args {
		arg = strings.ReplaceAll(arg, "{{output}}", outputPath)
		arg = strings.ReplaceAll(arg, "{{workdir}}", workDir)
		resolved[i] = arg
	}
	if onLog == nil {
		onLog = func(string, string) {}
	}

	started := time.Now()
	cmd := exec.CommandContext(ctx, r.bin, resolved...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanup()
		return Result{}, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cleanup()
		return Result{}, fmt.Errorf("create stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cleanup()
		return Result{}, fmt.Errorf("start ffmpeg: %w", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanLines(stdout, "stdout", onLog)
	}()
	go func() {
		defer wg.Done()
		scanLines(stderr, "stderr", onLog)
	}()
	wg.Wait()
	waitErr := cmd.Wait()
	duration := time.Since(started)

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	result := Result{
		OutputPath: outputPath,
		OutputName: name,
		ExitCode:   exitCode,
		Duration:   duration,
	}

	if waitErr != nil {
		cleanup()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, ctxErr
		}
		return result, waitErr
	}

	info, statErr := os.Stat(outputPath)
	if statErr != nil || info.IsDir() {
		cleanup()
		return result, ErrOutputMissing
	}

	result.WorkDir = workDir
	return result, nil
}

func scanLines(r io.Reader, stream string, onLog LogFunc) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	scanner.Split(splitOnNewline)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		onLog(stream, line)
	}
}

func splitOnNewline(data []byte, atEOF bool) (advance int, token []byte, err error) {
	for i, b := range data {
		if b == '\n' || b == '\r' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		if len(data) == 0 {
			return 0, nil, nil
		}
		return len(data), data, nil
	}
	return 0, nil, nil
}

func SanitizeOutputName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(filepath.Clean(name))
	if name == "." || name == "/" || name == "" {
		return "output"
	}
	return name
}
