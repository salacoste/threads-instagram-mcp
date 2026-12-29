package transcode

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

const (
	maxStderrBytes = 64 << 10  // 64 KiB cap on captured stderr
	maxStdoutBytes = 4 << 20   // 4 MiB cap on captured stdout (ffprobe JSON / encoders list)
	cmdWaitDelay   = 5 * time.Second
)

// cmdRunner is the injectable subprocess seam for deterministic unit testing without ffmpeg.
type cmdRunner interface {
	Run(ctx context.Context, bin string, args []string, onStdoutLine func(line string)) (stdout, stderr []byte, err error)
}

type execCmdRunner struct{}

func (execCmdRunner) Run(ctx context.Context, bin string, args []string, onStdoutLine func(line string)) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// #nosec G204 -- bin is validated to a regular executable path and args are static Go arrays (zero shell).
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = nil
	configureProcessGroup(cmd)
	cmd.WaitDelay = cmdWaitDelay

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("stderr pipe: %w", err)
	}

	var stdoutPipe io.ReadCloser
	if onStdoutLine != nil {
		stdoutPipe, err = cmd.StdoutPipe()
		if err != nil {
			return nil, nil, fmt.Errorf("stdout pipe: %w", err)
		}
	}

	var stdoutBuf bytes.Buffer
	if onStdoutLine == nil {
		cmd.Stdout = &limitedWriter{w: &stdoutBuf, max: maxStdoutBytes}
	}

	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}

	var (
		stderrBuf bytes.Buffer
		wg        sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(&stderrBuf, io.LimitReader(stderrPipe, maxStderrBytes))
		_, _ = io.Copy(io.Discard, stderrPipe)
	}()

	if stdoutPipe != nil {
		sc := bufio.NewScanner(stdoutPipe)
		sc.Buffer(make([]byte, 4096), 256<<10)
		for sc.Scan() {
			onStdoutLine(sc.Text())
		}
		_, _ = io.Copy(io.Discard, stdoutPipe)
	}

	wg.Wait()
	waitErr := cmd.Wait()
	if waitErr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return stdoutBuf.Bytes(), stderrBuf.Bytes(), context.DeadlineExceeded
	}
	if waitErr != nil && errors.Is(ctx.Err(), context.Canceled) {
		return stdoutBuf.Bytes(), stderrBuf.Bytes(), context.Canceled
	}
	return stdoutBuf.Bytes(), stderrBuf.Bytes(), waitErr
}

type limitedWriter struct {
	w   io.Writer
	n   int64
	max int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n >= l.max {
		return len(p), nil
	}
	rem := l.max - l.n
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := l.w.Write(p)
	l.n += int64(n)
	return len(p), err
}
