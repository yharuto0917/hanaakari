//go:build unix

package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const waitDelayGrace = 500 * time.Millisecond

func newShellCommand(ctx context.Context, command string) *exec.Cmd {
	//nolint:gosec // G204: directExecutor intentionally executes requested shell commands via /bin/sh -c.
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

// configureCommandProcess places the subprocess in its own process group and enforces F14
// cleanup: SIGTERM to -pgid (mapping ESRCH to os.ErrProcessDone) followed by a waitFinished-guarded
// SIGKILL to -pgid after waitDelay so grandchild processes cannot survive WaitDelay.
func configureCommandProcess(cmd *exec.Cmd, waitDelay time.Duration) commandProcessHandle {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = waitDelay + waitDelayGrace

	var (
		mu           sync.Mutex
		waitFinished bool
		killTimer    *time.Timer
		canceled     atomic.Bool
	)

	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return os.ErrProcessDone
		}
		pgid := cmd.Process.Pid
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		if err != nil {
			return err
		}
		canceled.Store(true)

		mu.Lock()
		if !waitFinished {
			killTimer = time.AfterFunc(waitDelay, func() {
				mu.Lock()
				defer mu.Unlock()
				if waitFinished {
					return
				}
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			})
		}
		mu.Unlock()

		return nil
	}

	return commandProcessHandle{
		finish: func() {
			mu.Lock()
			waitFinished = true
			if killTimer != nil {
				killTimer.Stop()
			}
			mu.Unlock()
		},
		killGroup: func() {
			if cmd.Process == nil || cmd.Process.Pid <= 0 {
				return
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		},
		wasCanceled: canceled.Load,
	}
}
