package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Command execution limits and defaults aligned with the internal/sandbox contract.
const (
	// DefaultCommandTimeout is the default per-command timeout when a request specifies zero.
	DefaultCommandTimeout = 2 * time.Minute
	// MaxCommandTimeout is the upper bound applied to any single command timeout.
	MaxCommandTimeout = 300 * time.Second
	// DefaultCommandMaxOutputBytes is the default per-stream output cap (256KiB).
	DefaultCommandMaxOutputBytes = 256 * 1024
	// DefaultCommandWaitDelay is the grace period between SIGTERM and SIGKILL on cancellation.
	DefaultCommandWaitDelay = 2 * time.Second
)

// ErrInvalidCommand indicates that a command execution request or configuration is invalid.
var ErrInvalidCommand = errors.New("tools: invalid command")

// ExecRequest describes a single shell command invocation passed to a [CommandExecutor].
//
// Command must be non-empty (not whitespace-only) and is executed via /bin/sh -c.
// WorkDir optionally overrides the executor's configured default working directory when non-empty.
// Timeout controls the per-command deadline: 0 delegates to the executor default
// ([DefaultCommandTimeout], 2m), positive values exceeding [MaxCommandTimeout] (300s) are capped,
// and negative values are rejected with [ErrInvalidCommand].
type ExecRequest struct {
	Command string
	WorkDir string
	Timeout time.Duration
}

// ExecResult holds the structured output and termination metadata of a command execution.
//
// Stdout and Stderr are each independently capped at the executor's per-stream byte limit
// ([DefaultCommandMaxOutputBytes], 256KiB) without inducing SIGPIPE on the child process (F14).
// ExitCode is 0 on success, the process exit status on normal non-zero exit, or -1 when
// terminated without a numeric exit code (for example, killed by signal or timeout).
// TimedOut is true when termination was caused by a per-command timeout or parent deadline.
// Truncated is true when either Stdout or Stderr exceeded the per-stream byte limit.
type ExecResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	TimedOut  bool
	Truncated bool
}

// CommandExecutor abstracts shell command execution so callers such as the bash tool
// can swap direct execution for OS-native sandbox backends (internal/sandbox) without modification.
//
// Implementations must follow this error boundary contract:
//   - Normal exit, non-zero process exit, and per-command timeout (while parent ctx is still active)
//     return (ExecResult, nil) with ExitCode and TimedOut populated.
//   - Parent ctx cancellation or parent deadline expiration, invalid requests ([ErrInvalidCommand]),
//     and process launch/infrastructure errors return a non-nil wrapped error.
type CommandExecutor interface {
	Exec(ctx context.Context, req ExecRequest) (ExecResult, error)
}

// DirectExecutorOption configures a direct [CommandExecutor] created by [NewDirectExecutor].
type DirectExecutorOption func(*directExecutor) error

// WithDirectTimeout sets the default per-command timeout used when [ExecRequest.Timeout] is zero.
// A zero duration restores [DefaultCommandTimeout]; negative values or values exceeding
// [MaxCommandTimeout] are rejected with [ErrInvalidCommand].
func WithDirectTimeout(d time.Duration) DirectExecutorOption {
	return func(e *directExecutor) error {
		if d < 0 {
			return fmt.Errorf("%w: default timeout must not be negative: %v", ErrInvalidCommand, d)
		}
		if d > MaxCommandTimeout {
			return fmt.Errorf("%w: default timeout %v exceeds maximum %v", ErrInvalidCommand, d, MaxCommandTimeout)
		}
		if d == 0 {
			e.defaultTimeout = DefaultCommandTimeout
			return nil
		}
		e.defaultTimeout = d
		return nil
	}
}

// WithDirectMaxOutputBytes sets the per-stream (stdout and stderr) byte limit before truncation.
// A zero value restores [DefaultCommandMaxOutputBytes]; negative values are rejected.
func WithDirectMaxOutputBytes(n int) DirectExecutorOption {
	return func(e *directExecutor) error {
		if n < 0 {
			return fmt.Errorf("%w: max output bytes must not be negative, got %d", ErrInvalidCommand, n)
		}
		if n == 0 {
			e.maxOutputBytes = DefaultCommandMaxOutputBytes
			return nil
		}
		e.maxOutputBytes = n
		return nil
	}
}

// WithDirectWaitDelay sets the grace period before escalating canceled process groups to SIGKILL.
// A zero duration restores [DefaultCommandWaitDelay]; negative values or values exceeding
// [MaxCommandTimeout] are rejected with [ErrInvalidCommand].
func WithDirectWaitDelay(d time.Duration) DirectExecutorOption {
	return func(e *directExecutor) error {
		if d < 0 {
			return fmt.Errorf("%w: wait delay must not be negative: %v", ErrInvalidCommand, d)
		}
		if d > MaxCommandTimeout {
			return fmt.Errorf("%w: wait delay %v exceeds maximum %v", ErrInvalidCommand, d, MaxCommandTimeout)
		}
		if d == 0 {
			e.waitDelay = DefaultCommandWaitDelay
			return nil
		}
		e.waitDelay = d
		return nil
	}
}

type commandProcessHandle struct {
	finish      func()
	killGroup   func()
	wasCanceled func() bool
}

type directExecutor struct {
	workDir        string
	defaultTimeout time.Duration
	maxOutputBytes int
	waitDelay      time.Duration
}

// NewDirectExecutor creates a baseline [CommandExecutor] backed directly by os/exec
// using workDir as the default working directory.
func NewDirectExecutor(workDir string, opts ...DirectExecutorOption) (CommandExecutor, error) {
	e := &directExecutor{
		workDir:        workDir,
		defaultTimeout: DefaultCommandTimeout,
		maxOutputBytes: DefaultCommandMaxOutputBytes,
		waitDelay:      DefaultCommandWaitDelay,
	}
	for i, opt := range opts {
		if opt == nil {
			return nil, fmt.Errorf("%w: direct executor option at index %d is nil", ErrInvalidCommand, i)
		}
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Exec runs req.Command in a shell subprocess, capping stdout and stderr without triggering
// SIGPIPE and returning non-zero exits or per-command timeouts as structured [ExecResult] values.
func (e *directExecutor) Exec(ctx context.Context, req ExecRequest) (ExecResult, error) {
	if e == nil {
		return ExecResult{}, fmt.Errorf("%w: direct executor is nil", ErrInvalidCommand)
	}
	if ctx == nil {
		return ExecResult{}, fmt.Errorf("%w: context must not be nil", ErrInvalidCommand)
	}
	if strings.TrimSpace(req.Command) == "" {
		return ExecResult{}, fmt.Errorf("%w: command must not be empty", ErrInvalidCommand)
	}
	if req.Timeout < 0 {
		return ExecResult{}, fmt.Errorf("%w: timeout must not be negative: %v", ErrInvalidCommand, req.Timeout)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		res := ExecResult{ExitCode: -1}
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			res.TimedOut = true
		}
		return res, fmt.Errorf("tools: command canceled: %w", ctxErr)
	}

	timeout := req.Timeout
	if timeout == 0 {
		timeout = e.defaultTimeout
	}
	if timeout > MaxCommandTimeout {
		timeout = MaxCommandTimeout
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := newShellCommand(execCtx, req.Command)
	dir := req.WorkDir
	if dir == "" {
		dir = e.workDir
	}
	if dir != "" {
		cmd.Dir = dir
	}

	stdout := newLimitedBuffer(e.maxOutputBytes)
	stderr := newLimitedBuffer(e.maxOutputBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	proc := configureCommandProcess(cmd, e.waitDelay)

	if startErr := cmd.Start(); startErr != nil {
		proc.finish()
		if ctxErr := ctx.Err(); ctxErr != nil {
			res := ExecResult{ExitCode: -1}
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				res.TimedOut = true
			}
			return res, fmt.Errorf("tools: command canceled: %w", ctxErr)
		}
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			return ExecResult{ExitCode: -1, TimedOut: true}, nil
		}
		return ExecResult{ExitCode: -1}, fmt.Errorf("tools: start command: %w", startErr)
	}

	waitErr := cmd.Wait()
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		proc.killGroup()
	}
	proc.finish()

	res := ExecResult{
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.isTruncated() || stderr.isTruncated(),
	}

	var exitErr *exec.ExitError
	if waitErr != nil {
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			res.TimedOut = true
		}
		return res, fmt.Errorf("tools: command canceled: %w", ctxErr)
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) && (waitErr != nil || proc.wasCanceled()) {
		res.TimedOut = true
		return res, nil
	}
	if waitErr == nil {
		return res, nil
	}
	if exitErr != nil {
		return res, nil
	}
	return res, fmt.Errorf("tools: wait command: %w", waitErr)
}

// limitedBuffer captures at most limit bytes and silently discards additional writes
// while returning (len(p), nil) so writers connected via OS pipes do not fail with SIGPIPE (F14).
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	if limit < 0 {
		limit = 0
	}
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	if n == 0 {
		return 0, nil
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return n, nil
	}
	if n > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return n, nil
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) isTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
