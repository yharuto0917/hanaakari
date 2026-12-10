package tools

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// BashToolName is the canonical name of the built-in bash tool.
const BashToolName = "bash"

const (
	bashToolDescription      = "Execute a shell command in the workspace via /bin/sh -c and return stdout, stderr, exit code, and timeout/truncation status."
	maxCommandTimeoutSeconds = int(MaxCommandTimeout / time.Second)
)

// BashInput defines the structured parameters accepted by the built-in bash tool.
type BashInput struct {
	Command        string `json:"command" jsonschema:"Shell command to execute via /bin/sh -c."`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"Optional command timeout in seconds. Zero uses the executor default (120s); positive values are capped at 300s."`
}

// BashOutput defines the structured output returned by the built-in bash tool.
type BashOutput struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exit_code"`
	TimedOut  bool   `json:"timed_out"`
	Truncated bool   `json:"truncated"`
}

// NewBash builds the built-in bash tool [Definition] backed by executor.
// The tool is classified as [RiskExec].
func NewBash(executor CommandExecutor) (Definition, error) {
	if executor == nil {
		return Definition{}, fmt.Errorf("%w: bash command executor must not be nil", ErrInvalidTool)
	}

	return NewCustom(
		BashToolName,
		bashToolDescription,
		RiskExec,
		func(ctx context.Context, in BashInput) (BashOutput, error) {
			return executeBash(ctx, executor, in)
		},
	)
}

func executeBash(ctx context.Context, executor CommandExecutor, in BashInput) (BashOutput, error) {
	if strings.TrimSpace(in.Command) == "" {
		return BashOutput{}, fmt.Errorf("%w: command must not be empty", ErrInvalidCommand)
	}
	if in.TimeoutSeconds < 0 {
		return BashOutput{}, fmt.Errorf("%w: timeout_seconds must not be negative, got %d", ErrInvalidCommand, in.TimeoutSeconds)
	}

	var timeout time.Duration
	if in.TimeoutSeconds > 0 {
		if in.TimeoutSeconds > maxCommandTimeoutSeconds {
			timeout = MaxCommandTimeout
		} else {
			timeout = time.Duration(in.TimeoutSeconds) * time.Second
		}
	}

	res, err := executor.Exec(ctx, ExecRequest{
		Command: in.Command,
		Timeout: timeout,
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return BashOutput{}, fmt.Errorf("bash: %w", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			exitCode := res.ExitCode
			if exitCode == 0 {
				exitCode = -1
			}
			return BashOutput{
				Stdout:    res.Stdout,
				Stderr:    res.Stderr,
				ExitCode:  exitCode,
				TimedOut:  true,
				Truncated: res.Truncated,
			}, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return BashOutput{
				Stdout:    res.Stdout,
				Stderr:    res.Stderr,
				ExitCode:  exitErr.ExitCode(),
				TimedOut:  res.TimedOut,
				Truncated: res.Truncated,
			}, nil
		}
		return BashOutput{}, fmt.Errorf("bash: %w", err)
	}

	return BashOutput(res), nil
}
