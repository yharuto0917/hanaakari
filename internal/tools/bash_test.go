package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"

	"github.com/yharuto0917/hanaakari/internal/tools"
)

type stubCommandExecutor struct {
	mu       sync.Mutex
	requests []tools.ExecRequest
	fn       func(ctx context.Context, req tools.ExecRequest) (tools.ExecResult, error)
}

func (s *stubCommandExecutor) Exec(ctx context.Context, req tools.ExecRequest) (tools.ExecResult, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	fn := s.fn
	s.mu.Unlock()

	if fn == nil {
		return tools.ExecResult{}, nil
	}
	return fn(ctx, req)
}

func (s *stubCommandExecutor) lastRequest() (tools.ExecRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.requests) == 0 {
		return tools.ExecRequest{}, false
	}
	return s.requests[len(s.requests)-1], true
}

func (s *stubCommandExecutor) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func assertBashResultFields(
	t *testing.T,
	got map[string]any,
	wantStdout, wantStderr string,
	wantExitCode int,
	wantTimedOut, wantTruncated bool,
) {
	t.Helper()

	if stdout, ok := got["stdout"].(string); !ok || stdout != wantStdout {
		t.Errorf("stdout = %#v, want %q", got["stdout"], wantStdout)
	}
	if stderr, ok := got["stderr"].(string); !ok || stderr != wantStderr {
		t.Errorf("stderr = %#v, want %q", got["stderr"], wantStderr)
	}
	if exitCode, ok := got["exit_code"].(float64); !ok || int(exitCode) != wantExitCode {
		t.Errorf("exit_code = %#v, want %d", got["exit_code"], wantExitCode)
	}
	if timedOut, ok := got["timed_out"].(bool); !ok || timedOut != wantTimedOut {
		t.Errorf("timed_out = %#v, want %v", got["timed_out"], wantTimedOut)
	}
	if truncated, ok := got["truncated"].(bool); !ok || truncated != wantTruncated {
		t.Errorf("truncated = %#v, want %v", got["truncated"], wantTruncated)
	}
}

func TestNewBashDefinitionAndSchema(t *testing.T) {
	t.Parallel()

	t.Run("nil executor rejected", func(t *testing.T) {
		t.Parallel()

		if _, err := tools.NewBash(nil); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("NewBash(nil) err = %v, want %v", err, tools.ErrInvalidTool)
		}
	})

	t.Run("metadata, registry integration, and portable JSON schema", func(t *testing.T) {
		t.Parallel()

		execStub := &stubCommandExecutor{}
		def, err := tools.NewBash(execStub)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}
		if def.Name != tools.BashToolName {
			t.Errorf("Name = %q, want %q", def.Name, tools.BashToolName)
		}
		if def.Risk != tools.RiskExec {
			t.Errorf("Risk = %q, want %q", def.Risk, tools.RiskExec)
		}
		if strings.TrimSpace(def.Description) == "" {
			t.Error("Description is empty, want non-empty")
		}
		if def.ADKTool == nil {
			t.Fatal("ADKTool = nil, want non-nil")
		}

		reg, err := tools.NewRegistry(def)
		if err != nil {
			t.Fatalf("NewRegistry(bash) failed: %v", err)
		}
		if gotRisk := reg.Risk(tools.BashToolName); gotRisk != tools.RiskExec {
			t.Fatalf("Registry.Risk(bash) = %q, want %q", gotRisk, tools.RiskExec)
		}

		rp, ok := def.ADKTool.(requestProcessorADKTool)
		if !ok {
			t.Fatalf("ADKTool %T does not implement ProcessRequest", def.ADKTool)
		}
		var req model.LLMRequest
		if err = rp.ProcessRequest(newTestAgentContext(t.Context()), &req); err != nil {
			t.Fatalf("ProcessRequest failed: %v", err)
		}
		if req.Config == nil || len(req.Config.Tools) != 1 || len(req.Config.Tools[0].FunctionDeclarations) != 1 {
			t.Fatalf("unexpected packed tool config: %+v", req.Config)
		}
		decl := req.Config.Tools[0].FunctionDeclarations[0]
		if decl.Name != "bash" {
			t.Errorf("declaration Name = %q, want bash", decl.Name)
		}

		rawParams, err := json.Marshal(decl.ParametersJsonSchema)
		if err != nil {
			t.Fatalf("json.Marshal(ParametersJsonSchema) failed: %v", err)
		}
		var paramsSchema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err = json.Unmarshal(rawParams, &paramsSchema); err != nil {
			t.Fatalf("json.Unmarshal(ParametersJsonSchema) failed: %v", err)
		}
		if _, hasCmd := paramsSchema.Properties["command"]; !hasCmd {
			t.Errorf("ParametersJsonSchema missing command property: %s", rawParams)
		}
		if _, hasTimeout := paramsSchema.Properties["timeout_seconds"]; !hasTimeout {
			t.Errorf("ParametersJsonSchema missing timeout_seconds property: %s", rawParams)
		}
		if len(paramsSchema.Required) != 1 || paramsSchema.Required[0] != "command" {
			t.Errorf("ParametersJsonSchema required = %v, want [command]", paramsSchema.Required)
		}

		rawResp, err := json.Marshal(decl.ResponseJsonSchema)
		if err != nil {
			t.Fatalf("json.Marshal(ResponseJsonSchema) failed: %v", err)
		}
		respStr := string(rawResp)
		for _, field := range []string{`"stdout"`, `"stderr"`, `"exit_code"`, `"timed_out"`, `"truncated"`} {
			if !strings.Contains(respStr, field) {
				t.Errorf("ResponseJsonSchema missing %s: %s", field, respStr)
			}
		}
	})
}

func TestBashExecutionAndExitCodes(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	executor, err := tools.NewDirectExecutor(workDir)
	if err != nil {
		t.Fatalf("NewDirectExecutor failed: %v", err)
	}
	def, err := tools.NewBash(executor)
	if err != nil {
		t.Fatalf("NewBash failed: %v", err)
	}

	t.Run("zero exit separates stdout and stderr", func(t *testing.T) {
		t.Parallel()

		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command": "printf 'hello out'; printf 'hello err' >&2",
		})
		if runErr != nil {
			t.Fatalf("Run failed: %v", runErr)
		}
		assertBashResultFields(t, got, "hello out", "hello err", 0, false, false)
	})

	t.Run("non-zero exit returns structured output without Go error", func(t *testing.T) {
		t.Parallel()

		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command": "printf 'partial'; printf 'boom' >&2; exit 42",
		})
		if runErr != nil {
			t.Fatalf("non-zero exit returned unexpected error: %v", runErr)
		}
		assertBashResultFields(t, got, "partial", "boom", 42, false, false)
	})

	t.Run("stdin receives immediate EOF", func(t *testing.T) {
		t.Parallel()

		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command":         "cat",
			"timeout_seconds": 5,
		})
		if runErr != nil {
			t.Fatalf("Run cat failed: %v", runErr)
		}
		assertBashResultFields(t, got, "", "", 0, false, false)
	})
}

func TestBashAndDirectExecutorWorkDir(t *testing.T) {
	t.Parallel()

	defaultDir := t.TempDir()
	resolvedDefaultDir, err := filepath.EvalSymlinks(defaultDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(defaultDir) failed: %v", err)
	}

	overrideDir := t.TempDir()
	resolvedOverrideDir, err := filepath.EvalSymlinks(overrideDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(overrideDir) failed: %v", err)
	}

	executor, err := tools.NewDirectExecutor(defaultDir)
	if err != nil {
		t.Fatalf("NewDirectExecutor failed: %v", err)
	}
	def, err := tools.NewBash(executor)
	if err != nil {
		t.Fatalf("NewBash failed: %v", err)
	}

	t.Run("bash runs inside executor default workDir", func(t *testing.T) {
		t.Parallel()

		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command": "pwd -P",
		})
		if runErr != nil {
			t.Fatalf("Run pwd failed: %v", runErr)
		}
		assertBashResultFields(t, got, resolvedDefaultDir+"\n", "", 0, false, false)
	})

	t.Run("ExecRequest.WorkDir overrides default workDir", func(t *testing.T) {
		t.Parallel()

		res, execErr := executor.Exec(t.Context(), tools.ExecRequest{
			Command: "pwd -P",
			WorkDir: overrideDir,
		})
		if execErr != nil {
			t.Fatalf("Exec failed: %v", execErr)
		}
		if res.ExitCode != 0 || res.Stdout != resolvedOverrideDir+"\n" {
			t.Fatalf("Exec result = %+v, want exit 0 and stdout %q", res, resolvedOverrideDir+"\n")
		}
	})

	t.Run("non-existent workDir returns start error", func(t *testing.T) {
		t.Parallel()

		missingDir := filepath.Join(defaultDir, "does-not-exist")
		_, execErr := executor.Exec(t.Context(), tools.ExecRequest{
			Command: "echo hi",
			WorkDir: missingDir,
		})
		if execErr == nil {
			t.Fatal("Exec with missing workDir succeeded, want error")
		}
		if !errors.Is(execErr, os.ErrNotExist) {
			t.Fatalf("Exec with missing workDir err = %v, want %v", execErr, os.ErrNotExist)
		}

		missingExec, newErr := tools.NewDirectExecutor(missingDir)
		if newErr != nil {
			t.Fatalf("NewDirectExecutor(missingDir) failed: %v", newErr)
		}
		missingBash, newErr := tools.NewBash(missingExec)
		if newErr != nil {
			t.Fatalf("NewBash(missingExec) failed: %v", newErr)
		}
		_, runErr := runADKTool(t, t.Context(), missingBash.ADKTool, map[string]any{"command": "echo hi"})
		if !errors.Is(runErr, os.ErrNotExist) {
			t.Fatalf("bash Run with missing workDir err = %v, want %v", runErr, os.ErrNotExist)
		}
	})
}

func TestBashTimeoutDelegationCapAndExecution(t *testing.T) {
	t.Parallel()

	t.Run("timeout delegation and 300s cap", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			args        map[string]any
			wantTimeout time.Duration
		}{
			{
				name:        "omitted delegates to executor default",
				args:        map[string]any{"command": "echo ok"},
				wantTimeout: 0,
			},
			{
				name:        "zero delegates to executor default",
				args:        map[string]any{"command": "echo ok", "timeout_seconds": 0},
				wantTimeout: 0,
			},
			{
				name:        "positive below cap passes through",
				args:        map[string]any{"command": "echo ok", "timeout_seconds": 45},
				wantTimeout: 45 * time.Second,
			},
			{
				name:        "exact 300s cap",
				args:        map[string]any{"command": "echo ok", "timeout_seconds": 300},
				wantTimeout: tools.MaxCommandTimeout,
			},
			{
				name:        "above cap clamped to 300s",
				args:        map[string]any{"command": "echo ok", "timeout_seconds": 600},
				wantTimeout: tools.MaxCommandTimeout,
			},
			{
				name:        "huge value clamped without int64 overflow",
				args:        map[string]any{"command": "echo ok", "timeout_seconds": math.MaxInt32},
				wantTimeout: tools.MaxCommandTimeout,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				stub := &stubCommandExecutor{
					fn: func(_ context.Context, _ tools.ExecRequest) (tools.ExecResult, error) {
						return tools.ExecResult{Stdout: "ok\n"}, nil
					},
				}
				def, err := tools.NewBash(stub)
				if err != nil {
					t.Fatalf("NewBash failed: %v", err)
				}

				got, err := runADKTool(t, t.Context(), def.ADKTool, tc.args)
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				assertBashResultFields(t, got, "ok\n", "", 0, false, false)

				req, ok := stub.lastRequest()
				if !ok {
					t.Fatal("executor was not invoked")
				}
				if req.Timeout != tc.wantTimeout {
					t.Fatalf("ExecRequest.Timeout = %v, want %v", req.Timeout, tc.wantTimeout)
				}
			})
		}
	})

	t.Run("default timeout delegation expires with TimedOut=true", func(t *testing.T) {
		t.Parallel()

		executor, err := tools.NewDirectExecutor(
			t.TempDir(),
			tools.WithDirectTimeout(150*time.Millisecond),
			tools.WithDirectWaitDelay(100*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		start := time.Now()
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command": "printf 'started'; sleep 10",
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("per-command timeout returned unexpected Go error: %v", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("timeout command took %v, want prompt termination", elapsed)
		}
		if timedOut, ok := got["timed_out"].(bool); !ok || !timedOut {
			t.Fatalf("timed_out = %#v, want true (full result: %#v)", got["timed_out"], got)
		}
		if exitCode, ok := got["exit_code"].(float64); !ok || int(exitCode) == 0 {
			t.Fatalf("exit_code = %#v, want non-zero", got["exit_code"])
		}
	})

	t.Run("explicit bash timeout_seconds expires with TimedOut=true", func(t *testing.T) {
		t.Parallel()

		executor, err := tools.NewDirectExecutor(
			t.TempDir(),
			tools.WithDirectWaitDelay(100*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		start := time.Now()
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command":         "printf 'before-sleep'; sleep 10",
			"timeout_seconds": 1,
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("timeout_seconds=1 returned unexpected error: %v", err)
		}
		if elapsed > 4*time.Second {
			t.Fatalf("timeout_seconds=1 took %v, want ~1s", elapsed)
		}
		if timedOut, ok := got["timed_out"].(bool); !ok || !timedOut {
			t.Fatalf("timed_out = %#v, want true (full result: %#v)", got["timed_out"], got)
		}
		if stdout, _ := got["stdout"].(string); stdout != "before-sleep" {
			t.Errorf("stdout = %q, want %q", stdout, "before-sleep")
		}
	})

	t.Run("custom executor returning DeadlineExceeded or ExitError maps to structured output", func(t *testing.T) {
		t.Parallel()

		deadlineStub := &stubCommandExecutor{
			fn: func(_ context.Context, _ tools.ExecRequest) (tools.ExecResult, error) {
				return tools.ExecResult{Stdout: "partial"}, context.DeadlineExceeded
			},
		}
		deadlineDef, err := tools.NewBash(deadlineStub)
		if err != nil {
			t.Fatalf("NewBash(deadlineStub) failed: %v", err)
		}
		got, err := runADKTool(t, t.Context(), deadlineDef.ADKTool, map[string]any{"command": "slow"})
		if err != nil {
			t.Fatalf("Run(deadlineStub) returned error: %v", err)
		}
		assertBashResultFields(t, got, "partial", "", -1, true, false)

		exitErrCmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 7")
		rawExitErr := exitErrCmd.Run()
		if rawExitErr == nil {
			t.Fatal("expected exit 7 error")
		}
		exitStub := &stubCommandExecutor{
			fn: func(_ context.Context, _ tools.ExecRequest) (tools.ExecResult, error) {
				return tools.ExecResult{Stderr: "fail"}, rawExitErr
			},
		}
		exitDef, err := tools.NewBash(exitStub)
		if err != nil {
			t.Fatalf("NewBash(exitStub) failed: %v", err)
		}
		got, err = runADKTool(t, t.Context(), exitDef.ADKTool, map[string]any{"command": "fail"})
		if err != nil {
			t.Fatalf("Run(exitStub) returned error: %v", err)
		}
		assertBashResultFields(t, got, "", "fail", 7, false, false)
	})
}

func TestBashParentContextCancellationAndProcessGroup(t *testing.T) {
	t.Parallel()

	t.Run("already canceled parent context fails immediately", func(t *testing.T) {
		t.Parallel()

		executor, err := tools.NewDirectExecutor(t.TempDir())
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err = runADKTool(t, ctx, def.ADKTool, map[string]any{"command": "echo should-not-run"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run with canceled ctx err = %v, want %v", err, context.Canceled)
		}
	})

	t.Run("parent context deadline exceeded propagates error", func(t *testing.T) {
		t.Parallel()

		executor, err := tools.NewDirectExecutor(
			t.TempDir(),
			tools.WithDirectWaitDelay(100*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()

		_, err = runADKTool(t, ctx, def.ADKTool, map[string]any{
			"command":         "sleep 10",
			"timeout_seconds": 30,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Run with expired parent ctx err = %v, want %v", err, context.DeadlineExceeded)
		}
	})

	t.Run("parent cancel kills grandchildren including SIGTERM-ignoring subprocesses (F14)", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("process group signal checks require Unix")
		}

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(
			workDir,
			tools.WithDirectWaitDelay(150*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		pidFile := filepath.Join(workDir, "child.pid")
		readyFile := filepath.Join(workDir, "ready")
		cmdStr := fmt.Sprintf(
			"trap '' TERM; sleep 30 & echo $! > %q; : > %q; wait",
			pidFile, readyFile,
		)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		rt, ok := def.ADKTool.(runnableADKTool)
		if !ok {
			t.Fatalf("ADKTool %T does not implement Run", def.ADKTool)
		}

		errCh := make(chan error, 1)
		start := time.Now()
		go func() {
			_, runErr := rt.Run(newTestAgentContext(ctx), map[string]any{
				"command": cmdStr,
			})
			errCh <- runErr
		}()

		waitForFile(t, readyFile, 3*time.Second)
		rawPID, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("ReadFile(pidFile) failed: %v", err)
		}
		childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		if err != nil || childPID <= 0 {
			t.Fatalf("invalid child PID %q: %v", string(rawPID), err)
		}

		cancel()

		select {
		case runErr := <-errCh:
			if !errors.Is(runErr, context.Canceled) {
				t.Fatalf("Run err after parent cancel = %v, want %v", runErr, context.Canceled)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("command did not terminate promptly after parent context cancellation")
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("cancellation cleanup took %v, want prompt exit", elapsed)
		}

		waitForProcessExit(t, childPID, 2*time.Second)
	})

	t.Run("per-command timeout kills SIGTERM-ignoring grandchildren (F14)", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("process group signal checks require Unix")
		}

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(
			workDir,
			tools.WithDirectTimeout(200*time.Millisecond),
			tools.WithDirectWaitDelay(150*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		pidFile := filepath.Join(workDir, "child.pid")
		cmdStr := fmt.Sprintf("trap '' TERM; sleep 30 & echo $! > %q; wait", pidFile)

		start := time.Now()
		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if runErr != nil {
			t.Fatalf("per-command timeout returned unexpected error: %v", runErr)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("per-command timeout cleanup took %v, want prompt exit", elapsed)
		}
		if timedOut, _ := got["timed_out"].(bool); !timedOut {
			t.Fatalf("timed_out = %#v, want true (full result: %#v)", got["timed_out"], got)
		}
		if exitCode, _ := got["exit_code"].(float64); int(exitCode) == 0 {
			t.Fatalf("exit_code = %#v, want non-zero", got["exit_code"])
		}

		rawPID, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("ReadFile(pidFile) failed: %v", err)
		}
		childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		if err != nil || childPID <= 0 {
			t.Fatalf("invalid child PID %q: %v", string(rawPID), err)
		}
		waitForProcessExit(t, childPID, 2*time.Second)
	})

	t.Run("ErrWaitDelay kills orphaned grandchildren holding pipes open (F14)", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("process group signal checks require Unix")
		}

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(
			workDir,
			tools.WithDirectWaitDelay(150*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		pidFile := filepath.Join(workDir, "orphan.pid")
		// Parent shell exits 0 immediately while background sleep inherits stdout/stderr pipes.
		cmdStr := fmt.Sprintf("sleep 30 & echo $! > %q", pidFile)

		start := time.Now()
		_, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if !errors.Is(runErr, exec.ErrWaitDelay) {
			t.Fatalf("Run with pipe-holding background child err = %v, want %v", runErr, exec.ErrWaitDelay)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("WaitDelay cleanup took %v, want prompt exit", elapsed)
		}

		rawPID, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("ReadFile(pidFile) failed: %v", err)
		}
		childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		if err != nil || childPID <= 0 {
			t.Fatalf("invalid child PID %q: %v", string(rawPID), err)
		}
		waitForProcessExit(t, childPID, 2*time.Second)
	})

	t.Run("SIGTERM trap exiting 0 preserves parent cancel and per-command timeout", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("POSIX signal traps require Unix")
		}

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(
			workDir,
			tools.WithDirectTimeout(150*time.Millisecond),
			tools.WithDirectWaitDelay(150*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		// Per-command timeout with SIGTERM trap exiting 0 must still report timed_out=true.
		got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
			"command": "trap 'exit 0' TERM; sleep 30 & wait",
		})
		if runErr != nil {
			t.Fatalf("timeout with exit-0 TERM trap returned unexpected error: %v", runErr)
		}
		if timedOut, _ := got["timed_out"].(bool); !timedOut {
			t.Fatalf("timed_out = %#v, want true (full result: %#v)", got["timed_out"], got)
		}

		// Parent cancellation with SIGTERM trap exiting 0 must still propagate context.Canceled.
		longExec, err := tools.NewDirectExecutor(
			workDir,
			tools.WithDirectWaitDelay(150*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		longDef, err := tools.NewBash(longExec)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		readyFile := filepath.Join(workDir, "trap-ready")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		rt, ok := longDef.ADKTool.(runnableADKTool)
		if !ok {
			t.Fatalf("ADKTool %T does not implement Run", longDef.ADKTool)
		}

		errCh := make(chan error, 1)
		go func() {
			_, cancelRunErr := rt.Run(newTestAgentContext(ctx), map[string]any{
				"command": fmt.Sprintf("trap 'exit 0' TERM; : > %q; sleep 30 & wait", readyFile),
			})
			errCh <- cancelRunErr
		}()

		waitForFile(t, readyFile, 3*time.Second)
		cancel()

		select {
		case cancelErr := <-errCh:
			if !errors.Is(cancelErr, context.Canceled) {
				t.Fatalf("parent cancel with exit-0 TERM trap err = %v, want %v", cancelErr, context.Canceled)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("command with exit-0 TERM trap did not terminate after parent cancel")
		}
	})
}

func TestBashLargeOutputTruncationNoSIGPIPE(t *testing.T) {
	t.Parallel()

	t.Run("exact default 256KiB boundary is not marked truncated", func(t *testing.T) {
		t.Parallel()

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(workDir)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		// Emit exactly 256 * 1024 = 262144 bytes using pure POSIX shell builtins.
		cmdStr := generateRepeated1KiBCmd(256)
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		stdout, _ := got["stdout"].(string)
		if len(stdout) != tools.DefaultCommandMaxOutputBytes {
			t.Fatalf("len(stdout) = %d, want %d", len(stdout), tools.DefaultCommandMaxOutputBytes)
		}
		if truncated, _ := got["truncated"].(bool); truncated {
			t.Fatal("truncated = true at exact 256KiB boundary, want false")
		}
		if exitCode, _ := got["exit_code"].(float64); int(exitCode) != 0 {
			t.Fatalf("exit_code = %v, want 0", exitCode)
		}
	})

	t.Run("256KiB + 1 byte truncates without SIGPIPE", func(t *testing.T) {
		t.Parallel()

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(workDir)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		cmdStr := generateRepeated1KiBCmd(256) + "; printf 'Z'"
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		stdout, _ := got["stdout"].(string)
		if len(stdout) != tools.DefaultCommandMaxOutputBytes {
			t.Fatalf("len(stdout) = %d, want %d", len(stdout), tools.DefaultCommandMaxOutputBytes)
		}
		if truncated, _ := got["truncated"].(bool); !truncated {
			t.Fatal("truncated = false for 256KiB+1 output, want true")
		}
		if exitCode, _ := got["exit_code"].(float64); int(exitCode) != 0 {
			t.Fatalf("exit_code = %v, want 0", exitCode)
		}
	})

	t.Run("1MiB output drains cleanly without SIGPIPE and preserves stderr (F14)", func(t *testing.T) {
		t.Parallel()

		workDir := t.TempDir()
		executor, err := tools.NewDirectExecutor(workDir)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		markerFile := filepath.Join(workDir, "completed")
		// If SIGPIPE killed the process while writing 1MiB to stdout, neither the marker file
		// nor the trailing stderr message would be produced, and exit_code would be non-zero.
		cmdStr := fmt.Sprintf(
			"%s; printf 'AFTER_WRITE' > %q; printf 'stderr-intact' >&2",
			generateRepeated1KiBCmd(1024),
			markerFile,
		)
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		stdout, _ := got["stdout"].(string)
		if len(stdout) != tools.DefaultCommandMaxOutputBytes {
			t.Fatalf("len(stdout) = %d, want %d", len(stdout), tools.DefaultCommandMaxOutputBytes)
		}
		if stderr, _ := got["stderr"].(string); stderr != "stderr-intact" {
			t.Errorf("stderr = %q, want %q", stderr, "stderr-intact")
		}
		if exitCode, _ := got["exit_code"].(float64); int(exitCode) != 0 {
			t.Errorf("exit_code = %v, want 0 (non-SIGPIPE)", exitCode)
		}
		if truncated, _ := got["truncated"].(bool); !truncated {
			t.Error("truncated = false, want true")
		}
		if timedOut, _ := got["timed_out"].(bool); timedOut {
			t.Error("timed_out = true, want false")
		}

		markerData, readErr := os.ReadFile(markerFile)
		if readErr != nil {
			t.Fatalf("marker file not created (child may have died from SIGPIPE): %v", readErr)
		}
		if string(markerData) != "AFTER_WRITE" {
			t.Fatalf("marker file content = %q, want AFTER_WRITE", string(markerData))
		}
	})

	t.Run("stderr overflow truncates independently without affecting stdout", func(t *testing.T) {
		t.Parallel()

		executor, err := tools.NewDirectExecutor(
			t.TempDir(),
			tools.WithDirectMaxOutputBytes(1024),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor failed: %v", err)
		}
		def, err := tools.NewBash(executor)
		if err != nil {
			t.Fatalf("NewBash failed: %v", err)
		}

		cmdStr := fmt.Sprintf("(%s) >&2; printf 'stdout-ok'", generateRepeated1KiBCmd(4))
		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"command": cmdStr})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		assertBashResultFields(t, got, "stdout-ok", strings.Repeat("a", 1024), 0, false, true)
	})
}

func TestBashAndDirectExecutorValidation(t *testing.T) {
	t.Parallel()

	t.Run("bash rejects empty command and negative timeout without invoking executor", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			args map[string]any
		}{
			{name: "empty command", args: map[string]any{"command": ""}},
			{name: "whitespace-only command", args: map[string]any{"command": "  \t\n  "}},
			{name: "negative timeout_seconds", args: map[string]any{"command": "echo hi", "timeout_seconds": -1}},
			{name: "large negative timeout_seconds", args: map[string]any{"command": "echo hi", "timeout_seconds": -999}},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				stub := &stubCommandExecutor{}
				def, err := tools.NewBash(stub)
				if err != nil {
					t.Fatalf("NewBash failed: %v", err)
				}

				_, err = runADKTool(t, t.Context(), def.ADKTool, tc.args)
				if !errors.Is(err, tools.ErrInvalidCommand) {
					t.Fatalf("Run(%s) err = %v, want %v", tc.name, err, tools.ErrInvalidCommand)
				}
				if stub.callCount() != 0 {
					t.Fatalf("executor invoked %d times on invalid input, want 0", stub.callCount())
				}
			})
		}
	})

	t.Run("directExecutor validates options and requests", func(t *testing.T) {
		t.Parallel()

		optCases := []struct {
			name string
			opt  tools.DirectExecutorOption
		}{
			{name: "nil option", opt: nil},
			{name: "negative timeout", opt: tools.WithDirectTimeout(-time.Second)},
			{name: "timeout above max", opt: tools.WithDirectTimeout(tools.MaxCommandTimeout + time.Second)},
			{name: "negative max output bytes", opt: tools.WithDirectMaxOutputBytes(-1)},
			{name: "negative wait delay", opt: tools.WithDirectWaitDelay(-time.Second)},
			{name: "wait delay above max", opt: tools.WithDirectWaitDelay(tools.MaxCommandTimeout + time.Second)},
		}
		for _, tc := range optCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				if _, err := tools.NewDirectExecutor(t.TempDir(), tc.opt); !errors.Is(err, tools.ErrInvalidCommand) {
					t.Fatalf("NewDirectExecutor(%s) err = %v, want %v", tc.name, err, tools.ErrInvalidCommand)
				}
			})
		}

		// Zero option values cleanly restore defaults.
		executor, err := tools.NewDirectExecutor(
			t.TempDir(),
			tools.WithDirectTimeout(0),
			tools.WithDirectMaxOutputBytes(0),
			tools.WithDirectWaitDelay(0),
		)
		if err != nil {
			t.Fatalf("NewDirectExecutor with zero options failed: %v", err)
		}

		if _, err = executor.Exec(t.Context(), tools.ExecRequest{Command: ""}); !errors.Is(err, tools.ErrInvalidCommand) {
			t.Fatalf("Exec empty command err = %v, want %v", err, tools.ErrInvalidCommand)
		}
		if _, err = executor.Exec(t.Context(), tools.ExecRequest{Command: "   \n"}); !errors.Is(err, tools.ErrInvalidCommand) {
			t.Fatalf("Exec whitespace command err = %v, want %v", err, tools.ErrInvalidCommand)
		}
		if _, err = executor.Exec(t.Context(), tools.ExecRequest{Command: "echo hi", Timeout: -time.Second}); !errors.Is(err, tools.ErrInvalidCommand) {
			t.Fatalf("Exec negative timeout err = %v, want %v", err, tools.ErrInvalidCommand)
		}
		//nolint:staticcheck // Intentionally verifying nil context defense-in-depth.
		if _, err = executor.Exec(nil, tools.ExecRequest{Command: "echo hi"}); !errors.Is(err, tools.ErrInvalidCommand) {
			t.Fatalf("Exec nil context err = %v, want %v", err, tools.ErrInvalidCommand)
		}
	})
}

func TestBashConcurrentExecutions(t *testing.T) {
	t.Parallel()

	executor, err := tools.NewDirectExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewDirectExecutor failed: %v", err)
	}
	def, err := tools.NewBash(executor)
	if err != nil {
		t.Fatalf("NewBash failed: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			want := fmt.Sprintf("worker-%d", i)
			got, runErr := runADKTool(t, t.Context(), def.ADKTool, map[string]any{
				"command": fmt.Sprintf("printf %q", want),
			})
			if runErr != nil {
				t.Errorf("worker %d Run failed: %v", i, runErr)
				return
			}
			if got["stdout"] != want {
				t.Errorf("worker %d stdout = %#v, want %q", i, got["stdout"], want)
			}
		})
	}
	wg.Wait()
}

// generateRepeated1KiBCmd returns a pure POSIX /bin/sh command that writes kib*1024 bytes of 'a'
// to stdout without external binaries or pipelines so SIGPIPE hits the shell directly if mishandled.
func generateRepeated1KiBCmd(kib int) string {
	return fmt.Sprintf(
		"s='aaaaaaaaaaaaaaaa'; s=\"$s$s$s$s\"; s=\"$s$s$s$s\"; s=\"$s$s$s$s\"; i=0; while [ $i -lt %d ]; do printf '%%s' \"$s\"; i=$((i + 1)); done",
		kib,
	)
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for file %s", path)
}

func waitForProcessExit(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after cancellation (orphan leak)", pid)
}
