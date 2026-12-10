//go:build !unix

package tools

import (
	"context"
	"os/exec"
	"time"
)

const waitDelayGrace = 500 * time.Millisecond

func newShellCommand(ctx context.Context, command string) *exec.Cmd {
	//nolint:gosec // G204: directExecutor intentionally executes requested shell commands via sh -c.
	return exec.CommandContext(ctx, "sh", "-c", command)
}

func configureCommandProcess(cmd *exec.Cmd, waitDelay time.Duration) commandProcessHandle {
	cmd.WaitDelay = waitDelay + waitDelayGrace
	return commandProcessHandle{
		finish:      func() {},
		killGroup:   func() {},
		wasCanceled: func() bool { return false },
	}
}
