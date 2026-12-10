package tools_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/adk/v2/model"

	"github.com/yharuto0917/hanaakari/internal/tools"
)

func mustWorkDirFS(t *testing.T, workDir string) tools.FS {
	t.Helper()

	fsys, err := tools.NewWorkDirFS(workDir)
	if err != nil {
		t.Fatalf("NewWorkDirFS(%q) failed: %v", workDir, err)
	}
	t.Cleanup(func() {
		if closeErr := fsys.Close(); closeErr != nil {
			t.Errorf("fsys.Close() failed: %v", closeErr)
		}
	})
	return fsys
}

func writeHostFile(t *testing.T, path string, data []byte, perm fs.FileMode) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("WriteFile(%q) failed: %v", path, err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("Chmod(%q, %o) failed: %v", path, perm, err)
	}
}

func TestNewWorkDirFSValidation(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	regularFile := filepath.Join(tmpDir, "not_a_dir.txt")
	writeHostFile(t, regularFile, []byte("file"), 0o644)

	cases := []struct {
		name    string
		workDir string
	}{
		{name: "empty", workDir: ""},
		{name: "whitespace", workDir: "   "},
		{name: "nul byte", workDir: tmpDir + "\x00"},
		{name: "invalid utf8", workDir: tmpDir + "\xff"},
		{name: "nonexistent", workDir: filepath.Join(tmpDir, "missing")},
		{name: "regular file", workDir: regularFile},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := tools.NewWorkDirFS(tc.workDir)
			if !errors.Is(err, tools.ErrInvalidPath) {
				t.Fatalf("NewWorkDirFS(%q) err = %v, want %v", tc.workDir, err, tools.ErrInvalidPath)
			}
		})
	}
}

func TestWorkDirFSBasicAndNormalization(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	fsys := mustWorkDirFS(t, workDir)

	// Write nested file atomically and verify parent dir creation + no leftover temp files.
	if err := fsys.WriteFileAtomic("nested/dir/hello.txt", []byte("hello world"), 0o640); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}

	entries, err := fsys.ReadDir("nested/dir")
	if err != nil {
		t.Fatalf("ReadDir(nested/dir) failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "hello.txt" {
		t.Fatalf("ReadDir(nested/dir) = %v, want single entry hello.txt (no temp files)", entries)
	}

	info, err := fsys.Stat("nested/dir/hello.txt")
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if gotPerm := info.Mode().Perm(); gotPerm != 0o640 {
		t.Fatalf("file perm = %04o, want 0640", gotPerm)
	}

	// Verify workspace-internal absolute paths (both raw and EvalSymlinks canonical path) normalize properly.
	realWorkDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q) failed: %v", workDir, err)
	}
	absPaths := []string{
		filepath.Join(workDir, "nested", "dir", "hello.txt"),
		filepath.Join(realWorkDir, "nested", "dir", "hello.txt"),
		"./nested/../nested/dir/hello.txt",
	}
	for _, p := range absPaths {
		got, readErr := fsys.ReadFile(p)
		if readErr != nil {
			t.Fatalf("ReadFile(%q) failed: %v", p, readErr)
		}
		if string(got) != "hello world" {
			t.Fatalf("ReadFile(%q) = %q, want %q", p, string(got), "hello world")
		}
	}

	// Verify root "." Stat and ReadDir, and directory ReadFile rejection.
	rootInfo, err := fsys.Stat(".")
	if err != nil || !rootInfo.IsDir() {
		t.Fatalf("Stat(.) = (%v, %v), want directory", rootInfo, err)
	}
	rootEntries, err := fsys.ReadDir(".")
	if err != nil || len(rootEntries) != 1 || rootEntries[0].Name() != "nested" {
		t.Fatalf("ReadDir(.) = (%v, %v), want [nested]", rootEntries, err)
	}
	if _, err = fsys.ReadFile("."); !errors.Is(err, tools.ErrIsDirectory) {
		t.Fatalf("ReadFile(.) err = %v, want %v", err, tools.ErrIsDirectory)
	}
	if _, err = fsys.ReadFile("nested"); !errors.Is(err, tools.ErrIsDirectory) {
		t.Fatalf("ReadFile(nested) err = %v, want %v", err, tools.ErrIsDirectory)
	}

	// Trailing slash on regular file must be rejected.
	if _, err = fsys.ReadFile("nested/dir/hello.txt/"); !errors.Is(err, tools.ErrInvalidPath) {
		t.Fatalf("ReadFile(hello.txt/) err = %v, want %v", err, tools.ErrInvalidPath)
	}
	if err = fsys.WriteFileAtomic("nested/dir/trailing/", []byte("bad"), 0o644); !errors.Is(err, tools.ErrIsDirectory) {
		t.Fatalf("WriteFileAtomic(trailing/) err = %v, want %v", err, tools.ErrIsDirectory)
	}

	// Verify perm == 0 defaults to 0o644 and special mode bits are masked off.
	if err = fsys.WriteFileAtomic("default_perm.txt", []byte("x"), 0); err != nil {
		t.Fatalf("WriteFileAtomic default perm failed: %v", err)
	}
	defInfo, err := fsys.Stat("default_perm.txt")
	if err != nil {
		t.Fatalf("Stat(default_perm.txt) failed: %v", err)
	}
	if defInfo.Mode().Perm() != 0o644 {
		t.Fatalf("default perm = %04o, want 0644", defInfo.Mode().Perm())
	}

	if err = fsys.WriteFileAtomic("masked_perm.txt", []byte("y"), fs.ModeSetuid|fs.ModeSticky|0o750); err != nil {
		t.Fatalf("WriteFileAtomic masked perm failed: %v", err)
	}
	maskedInfo, err := fsys.Stat("masked_perm.txt")
	if err != nil {
		t.Fatalf("Stat(masked_perm.txt) failed: %v", err)
	}
	if maskedInfo.Mode().Perm() != 0o750 {
		t.Fatalf("masked perm = %04o, want 0750", maskedInfo.Mode().Perm())
	}
	if maskedInfo.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		t.Fatalf("unexpected special mode bits: %v", maskedInfo.Mode())
	}

	// Writing to "." or an existing directory fails with ErrIsDirectory.
	if err = fsys.WriteFileAtomic(".", []byte("bad"), 0o644); !errors.Is(err, tools.ErrIsDirectory) {
		t.Fatalf("WriteFileAtomic(.) err = %v, want %v", err, tools.ErrIsDirectory)
	}
	if err = fsys.WriteFileAtomic("nested", []byte("bad"), 0o644); !errors.Is(err, tools.ErrIsDirectory) {
		t.Fatalf("WriteFileAtomic(nested) err = %v, want %v", err, tools.ErrIsDirectory)
	}
}

func TestWorkDirFSBoundaryAndSymlinkRejection(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workDir := filepath.Join(parent, "work")
	siblingDir := filepath.Join(parent, "work_sibling")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("MkdirAll workDir failed: %v", err)
	}
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll siblingDir failed: %v", err)
	}

	outsideFile := filepath.Join(parent, "outside.txt")
	danglingRelTarget := filepath.Join(parent, "dangling_outside.txt")
	danglingAbsTarget := filepath.Join(parent, "dangling_abs.txt")
	siblingFile := filepath.Join(siblingDir, "secret.txt")
	writeHostFile(t, outsideFile, []byte("secret"), 0o644)
	writeHostFile(t, siblingFile, []byte("sibling secret"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "root.txt"), []byte("root"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "sub", "inside.txt"), []byte("inside"), 0o644)

	mustSymlink := func(target, link string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("Symlink(%q, %q) failed: %v", target, link, err)
		}
	}
	// Escaping symlinks (file, directory, dangling, multi-hop chains).
	mustSymlink("../outside.txt", filepath.Join(workDir, "rel_escape"))
	mustSymlink("../dangling_outside.txt", filepath.Join(workDir, "dangling_rel_escape"))
	mustSymlink(outsideFile, filepath.Join(workDir, "abs_escape"))
	mustSymlink(danglingAbsTarget, filepath.Join(workDir, "dangling_abs_escape"))
	mustSymlink(siblingDir, filepath.Join(workDir, "dir_escape"))
	mustSymlink("../../outside.txt", filepath.Join(workDir, "sub", "sub_escape"))
	mustSymlink("sub/sub_escape", filepath.Join(workDir, "chain_escape"))
	mustSymlink(filepath.Join(workDir, "rel_escape"), filepath.Join(workDir, "abs_chain_escape"))

	// Internal symlinks (file, directory, absolute internal, subdirectory relative).
	mustSymlink("sub/inside.txt", filepath.Join(workDir, "internal_link"))
	mustSymlink("sub", filepath.Join(workDir, "dir_link"))
	mustSymlink(filepath.Join(workDir, "sub", "inside.txt"), filepath.Join(workDir, "abs_internal_link"))
	mustSymlink("../root.txt", filepath.Join(workDir, "sub", "up_link"))

	// Symlink loop.
	mustSymlink("loop_b", filepath.Join(workDir, "loop_a"))
	mustSymlink("loop_a", filepath.Join(workDir, "loop_b"))

	fsys := mustWorkDirFS(t, workDir)

	// Internal symlinks within workspace are allowed (both read and write).
	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "internal_link", want: "inside"},
		{path: "dir_link/inside.txt", want: "inside"},
		{path: "dir_link/../root.txt", want: "root"},
		{path: "abs_internal_link", want: "inside"},
		{path: "sub/up_link", want: "root"},
	} {
		got, readErr := fsys.ReadFile(tc.path)
		if readErr != nil || string(got) != tc.want {
			t.Fatalf("ReadFile(%q) = (%q, %v), want (%q, nil)", tc.path, string(got), readErr, tc.want)
		}
	}
	if err := fsys.WriteFileAtomic("dir_link/created_via_dir_link.txt", []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomic via internal dir_link failed: %v", err)
	}
	if got, readErr := os.ReadFile(filepath.Join(workDir, "sub", "created_via_dir_link.txt")); readErr != nil || string(got) != "ok" {
		t.Fatalf("created_via_dir_link.txt = (%q, %v), want (ok, nil)", string(got), readErr)
	}

	outsideCases := []struct {
		name string
		path string
	}{
		{name: "dotdot outside", path: "../outside.txt"},
		{name: "nested dotdot outside", path: "sub/../../outside.txt"},
		{name: "bare dotdot", path: ".."},
		{name: "absolute outside", path: outsideFile},
		{name: "prefix collision sibling", path: siblingFile},
		{name: "relative symlink escape", path: "rel_escape"},
		{name: "relative symlink escape trailing slash", path: "rel_escape/"},
		{name: "dangling relative symlink escape", path: "dangling_rel_escape"},
		{name: "absolute symlink escape", path: "abs_escape"},
		{name: "absolute symlink escape trailing slash", path: "abs_escape/"},
		{name: "dangling absolute symlink escape", path: "dangling_abs_escape"},
		{name: "intermediate dir symlink escape read/write", path: "dir_escape/secret.txt"},
		{name: "intermediate dir symlink nested new dir", path: "dir_escape/newdir/pwned.txt"},
		{name: "subdir relative symlink escape", path: "sub/sub_escape"},
		{name: "multi-hop symlink chain escape", path: "chain_escape"},
		{name: "abs-to-rel symlink chain escape", path: "abs_chain_escape"},
	}

	for _, tc := range outsideCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, readErr := fsys.ReadFile(tc.path); !errors.Is(readErr, tools.ErrPathOutsideRoot) {
				t.Errorf("ReadFile(%q) err = %v, want %v", tc.path, readErr, tools.ErrPathOutsideRoot)
			}
			if writeErr := fsys.WriteFileAtomic(tc.path, []byte("pwned"), 0o644); !errors.Is(writeErr, tools.ErrPathOutsideRoot) {
				t.Errorf("WriteFileAtomic(%q) err = %v, want %v", tc.path, writeErr, tools.ErrPathOutsideRoot)
			}
			if _, statErr := fsys.Stat(tc.path); !errors.Is(statErr, tools.ErrPathOutsideRoot) {
				t.Errorf("Stat(%q) err = %v, want %v", tc.path, statErr, tools.ErrPathOutsideRoot)
			}
			if _, dirErr := fsys.ReadDir(tc.path); !errors.Is(dirErr, tools.ErrPathOutsideRoot) {
				t.Errorf("ReadDir(%q) err = %v, want %v", tc.path, dirErr, tools.ErrPathOutsideRoot)
			}
		})
	}

	// Verify no files or directories were created outside workDir via dangling or dir symlinks.
	for _, mustNotExist := range []string{
		danglingRelTarget,
		danglingAbsTarget,
		filepath.Join(siblingDir, "newdir"),
	} {
		if _, statErr := os.Stat(mustNotExist); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("path %q should not have been created outside workDir (stat err = %v)", mustNotExist, statErr)
		}
	}

	// Verify symlink loop fails cleanly without hanging.
	if _, loopErr := fsys.ReadFile("loop_a"); !errors.Is(loopErr, tools.ErrInvalidPath) {
		t.Fatalf("ReadFile(loop_a) err = %v, want %v", loopErr, tools.ErrInvalidPath)
	}

	// Verify invalid paths fail with ErrInvalidPath.
	for _, invalid := range []string{"", "   ", "bad\x00path", "bad\xffpath"} {
		if _, statErr := fsys.Stat(invalid); !errors.Is(statErr, tools.ErrInvalidPath) {
			t.Errorf("Stat(%q) err = %v, want %v", invalid, statErr, tools.ErrInvalidPath)
		}
	}
}

func TestWorkDirFSNonRegularFIFORejection(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("FIFO test requires Unix mkfifo")
	}

	workDir := t.TempDir()
	fifoPath := filepath.Join(workDir, "pipe.fifo")
	if out, err := exec.CommandContext(t.Context(), "mkfifo", fifoPath).CombinedOutput(); err != nil {
		t.Skipf("mkfifo unavailable: %v (%s)", err, string(out))
	}

	fsys := mustWorkDirFS(t, workDir)
	readDef, err := tools.NewReadTool(fsys)
	if err != nil {
		t.Fatalf("NewReadTool failed: %v", err)
	}
	writeDef, err := tools.NewWriteTool(fsys)
	if err != nil {
		t.Fatalf("NewWriteTool failed: %v", err)
	}
	editDef, err := tools.NewEditTool(fsys)
	if err != nil {
		t.Fatalf("NewEditTool failed: %v", err)
	}

	if _, err = fsys.ReadFile("pipe.fifo"); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("workDirFS.ReadFile(fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if err = fsys.WriteFileAtomic("pipe.fifo", []byte("x"), 0o644); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("workDirFS.WriteFileAtomic(fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "pipe.fifo"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("read(fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{"path": "pipe.fifo", "content": "x"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("write(fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{"path": "pipe.fifo", "old_text": "a", "new_text": "b"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("edit(fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
}

func TestWorkDirFSCloseIdempotencyAndConcurrency(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	fsys, err := tools.NewWorkDirFS(workDir)
	if err != nil {
		t.Fatalf("NewWorkDirFS failed: %v", err)
	}

	if err = fsys.WriteFileAtomic("seed.txt", []byte("initial"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomic seed failed: %v", err)
	}

	// Exercise concurrent reads/writes/stats/readdirs before Close under -race.
	var wg sync.WaitGroup
	for i := range 6 {
		idx := i
		wg.Go(func() {
			name := fmt.Sprintf("worker_%d.txt", idx)
			for j := range 10 {
				content := fmt.Sprintf("w%d-iter%d", idx, j)
				if wErr := fsys.WriteFileAtomic(name, []byte(content), 0o644); wErr != nil {
					t.Errorf("concurrent WriteFileAtomic(%s) failed: %v", name, wErr)
					return
				}
				if _, rErr := fsys.ReadFile(name); rErr != nil {
					t.Errorf("concurrent ReadFile(%s) failed: %v", name, rErr)
					return
				}
				if _, sErr := fsys.Stat(name); sErr != nil {
					t.Errorf("concurrent Stat(%s) failed: %v", name, sErr)
					return
				}
				if _, dErr := fsys.ReadDir("."); dErr != nil {
					t.Errorf("concurrent ReadDir(.) failed: %v", dErr)
					return
				}
			}
		})
	}
	wg.Wait()

	// Close is idempotent.
	if err = fsys.Close(); err != nil {
		t.Fatalf("first Close() failed: %v", err)
	}
	if err = fsys.Close(); err != nil {
		t.Fatalf("second Close() failed: %v", err)
	}

	// All operations after Close fail with ErrFSClosed.
	if _, err = fsys.ReadFile("seed.txt"); !errors.Is(err, tools.ErrFSClosed) {
		t.Errorf("ReadFile after Close err = %v, want %v", err, tools.ErrFSClosed)
	}
	if err = fsys.WriteFileAtomic("after.txt", []byte("x"), 0o644); !errors.Is(err, tools.ErrFSClosed) {
		t.Errorf("WriteFileAtomic after Close err = %v, want %v", err, tools.ErrFSClosed)
	}
	if _, err = fsys.Stat("seed.txt"); !errors.Is(err, tools.ErrFSClosed) {
		t.Errorf("Stat after Close err = %v, want %v", err, tools.ErrFSClosed)
	}
	if _, err = fsys.ReadDir("."); !errors.Is(err, tools.ErrFSClosed) {
		t.Errorf("ReadDir after Close err = %v, want %v", err, tools.ErrFSClosed)
	}
}

func TestFileToolsMetadataSchemaAndRegistry(t *testing.T) {
	t.Parallel()

	// Nil FS is rejected by all three constructors.
	if _, err := tools.NewReadTool(nil); !errors.Is(err, tools.ErrInvalidTool) {
		t.Fatalf("NewReadTool(nil) err = %v, want %v", err, tools.ErrInvalidTool)
	}
	if _, err := tools.NewWriteTool(nil); !errors.Is(err, tools.ErrInvalidTool) {
		t.Fatalf("NewWriteTool(nil) err = %v, want %v", err, tools.ErrInvalidTool)
	}
	if _, err := tools.NewEditTool(nil); !errors.Is(err, tools.ErrInvalidTool) {
		t.Fatalf("NewEditTool(nil) err = %v, want %v", err, tools.ErrInvalidTool)
	}

	fsys := mustWorkDirFS(t, t.TempDir())
	readDef, err := tools.NewReadTool(fsys)
	if err != nil {
		t.Fatalf("NewReadTool failed: %v", err)
	}
	writeDef, err := tools.NewWriteTool(fsys)
	if err != nil {
		t.Fatalf("NewWriteTool failed: %v", err)
	}
	editDef, err := tools.NewEditTool(fsys)
	if err != nil {
		t.Fatalf("NewEditTool failed: %v", err)
	}

	reg, err := tools.NewRegistry(readDef, writeDef, editDef)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	if reg.Len() != 3 {
		t.Fatalf("reg.Len() = %d, want 3", reg.Len())
	}
	if reg.Risk("read") != tools.RiskReadOnly {
		t.Errorf("Risk(read) = %q, want %q", reg.Risk("read"), tools.RiskReadOnly)
	}
	if reg.Risk("write") != tools.RiskWrite {
		t.Errorf("Risk(write) = %q, want %q", reg.Risk("write"), tools.RiskWrite)
	}
	if reg.Risk("edit") != tools.RiskWrite {
		t.Errorf("Risk(edit) = %q, want %q", reg.Risk("edit"), tools.RiskWrite)
	}

	schemaChecks := []struct {
		def          tools.Definition
		wantProps    []string
		wantRequired []string
	}{
		{
			def:          readDef,
			wantProps:    []string{"path", "start_line", "end_line"},
			wantRequired: []string{"path"},
		},
		{
			def:          writeDef,
			wantProps:    []string{"path", "content"},
			wantRequired: []string{"path", "content"},
		},
		{
			def:          editDef,
			wantProps:    []string{"path", "old_text", "new_text", "replace_all"},
			wantRequired: []string{"path", "old_text", "new_text"},
		},
	}
	for _, sc := range schemaChecks {
		rp, ok := sc.def.ADKTool.(requestProcessorADKTool)
		if !ok {
			t.Fatalf("ADKTool %q does not implement ProcessRequest", sc.def.Name)
		}
		var req model.LLMRequest
		if procErr := rp.ProcessRequest(newTestAgentContext(t.Context()), &req); procErr != nil {
			t.Fatalf("ProcessRequest(%s) failed: %v", sc.def.Name, procErr)
		}
		if req.Config == nil || len(req.Config.Tools) != 1 || len(req.Config.Tools[0].FunctionDeclarations) != 1 {
			t.Fatalf("unexpected declaration pack for %s: %+v", sc.def.Name, req.Config)
		}
		decl := req.Config.Tools[0].FunctionDeclarations[0]
		rawSchema, marshalErr := json.Marshal(decl.ParametersJsonSchema)
		if marshalErr != nil {
			t.Fatalf("json.Marshal schema for %s failed: %v", sc.def.Name, marshalErr)
		}

		var parsed struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if unmarshalErr := json.Unmarshal(rawSchema, &parsed); unmarshalErr != nil {
			t.Fatalf("json.Unmarshal schema for %s failed: %v", sc.def.Name, unmarshalErr)
		}
		for _, prop := range sc.wantProps {
			if _, exists := parsed.Properties[prop]; !exists {
				t.Errorf("tool %s schema missing property %q: %s", sc.def.Name, prop, string(rawSchema))
			}
		}
		if !slices.Equal(parsed.Required, sc.wantRequired) {
			t.Errorf("tool %s schema required = %v, want %v", sc.def.Name, parsed.Required, sc.wantRequired)
		}
	}
}

func TestReadToolSuccessLineRangesAndTruncation(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	fsys := mustWorkDirFS(t, workDir)
	readDef, err := tools.NewReadTool(fsys)
	if err != nil {
		t.Fatalf("NewReadTool failed: %v", err)
	}

	writeHostFile(t, filepath.Join(workDir, "lines.txt"), []byte("line1\nline2\nline3\nline4\nline5\n"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "no_trailing_nl.txt"), []byte("alpha\nbeta"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "crlf.txt"), []byte("first\r\nsecond\r\n"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "empty.txt"), nil, 0o644)

	t.Run("full file read via relative and workspace absolute paths", func(t *testing.T) {
		t.Parallel()

		realWorkDir, evalErr := filepath.EvalSymlinks(workDir)
		if evalErr != nil {
			t.Fatalf("EvalSymlinks failed: %v", evalErr)
		}
		for _, p := range []string{
			"lines.txt",
			filepath.Join(workDir, "lines.txt"),
			filepath.Join(realWorkDir, "lines.txt"),
		} {
			got, runErr := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": p})
			if runErr != nil {
				t.Fatalf("read(%q) failed: %v", p, runErr)
			}
			if got["content"] != "line1\nline2\nline3\nline4\nline5\n" {
				t.Errorf("read(%q) content = %q", p, got["content"])
			}
			if got["start_line"] != float64(1) || got["end_line"] != float64(5) || got["total_lines"] != float64(5) {
				t.Errorf("read(%q) line metadata = (%v, %v, %v), want (1, 5, 5)", p, got["start_line"], got["end_line"], got["total_lines"])
			}
			if got["truncated"] != false {
				t.Errorf("read(%q) truncated = %v, want false", p, got["truncated"])
			}
		}
	})

	t.Run("line ranges including clamping and crlf and no trailing newline", func(t *testing.T) {
		t.Parallel()

		// Middle range.
		got, runErr := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "lines.txt",
			"start_line": 2,
			"end_line":   4,
		})
		if runErr != nil {
			t.Fatalf("read middle range failed: %v", runErr)
		}
		if got["content"] != "line2\nline3\nline4\n" {
			t.Errorf("content = %q, want lines 2..4", got["content"])
		}
		if got["start_line"] != float64(2) || got["end_line"] != float64(4) || got["total_lines"] != float64(5) {
			t.Errorf("line metadata = (%v, %v, %v), want (2, 4, 5)", got["start_line"], got["end_line"], got["total_lines"])
		}

		// start_line only, end_line omitted.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "lines.txt",
			"start_line": 4,
		})
		if runErr != nil {
			t.Fatalf("read start_line only failed: %v", runErr)
		}
		if got["content"] != "line4\nline5\n" || got["start_line"] != float64(4) || got["end_line"] != float64(5) {
			t.Errorf("unexpected start_line-only result: %#v", got)
		}

		// end_line only, start_line omitted.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":     "lines.txt",
			"end_line": 2,
		})
		if runErr != nil {
			t.Fatalf("read end_line only failed: %v", runErr)
		}
		if got["content"] != "line1\nline2\n" || got["start_line"] != float64(1) || got["end_line"] != float64(2) {
			t.Errorf("unexpected end_line-only result: %#v", got)
		}

		// end_line exceeding total_lines clamps to total_lines.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "lines.txt",
			"start_line": 3,
			"end_line":   999,
		})
		if runErr != nil {
			t.Fatalf("read clamped end_line failed: %v", runErr)
		}
		if got["content"] != "line3\nline4\nline5\n" || got["end_line"] != float64(5) {
			t.Errorf("unexpected clamped result: %#v", got)
		}

		// No trailing newline.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "no_trailing_nl.txt",
			"start_line": 2,
			"end_line":   2,
		})
		if runErr != nil {
			t.Fatalf("read no_trailing_nl failed: %v", runErr)
		}
		if got["content"] != "beta" || got["total_lines"] != float64(2) {
			t.Errorf("unexpected no_trailing_nl result: %#v", got)
		}

		// CRLF preserved.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "crlf.txt",
			"start_line": 1,
			"end_line":   1,
		})
		if runErr != nil {
			t.Fatalf("read crlf failed: %v", runErr)
		}
		if got["content"] != "first\r\n" || got["total_lines"] != float64(2) {
			t.Errorf("unexpected crlf result: %#v", got)
		}

		// Empty file.
		got, runErr = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "empty.txt"})
		if runErr != nil {
			t.Fatalf("read empty file failed: %v", runErr)
		}
		if got["content"] != "" || got["start_line"] != float64(0) || got["end_line"] != float64(0) || got["total_lines"] != float64(0) || got["truncated"] != false {
			t.Errorf("unexpected empty file result: %#v", got)
		}
	})

	t.Run("256KiB truncation respects UTF-8 rune boundaries and allows line-range pagination", func(t *testing.T) {
		t.Parallel()

		// Build a file > 256KiB using multi-byte UTF-8 lines ("あ" is 3 bytes).
		// Prefix 1 byte so 3-byte runes straddle the 256KiB boundary.
		var buf strings.Builder
		const lineCount = 4000
		buf.WriteString("x\n")
		for i := 2; i <= lineCount; i++ {
			fmt.Fprintf(&buf, "%04d:%s\n", i, strings.Repeat("あ", 25))
		}
		if buf.Len() <= tools.MaxReadBytes {
			t.Fatalf("test fixture len = %d, want > %d", buf.Len(), tools.MaxReadBytes)
		}
		writeHostFile(t, filepath.Join(workDir, "large_utf8.txt"), []byte(buf.String()), 0o644)

		got, runErr := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "large_utf8.txt"})
		if runErr != nil {
			t.Fatalf("read large_utf8.txt failed: %v", runErr)
		}
		content, ok := got["content"].(string)
		if !ok {
			t.Fatalf("content type = %T, want string", got["content"])
		}
		if got["truncated"] != true {
			t.Fatalf("truncated = %v, want true", got["truncated"])
		}
		if len(content) > tools.MaxReadBytes || len(content) < tools.MaxReadBytes-4 {
			t.Fatalf("len(content) = %d, want in [%d, %d]", len(content), tools.MaxReadBytes-4, tools.MaxReadBytes)
		}
		if !utf8.ValidString(content) {
			t.Fatal("truncated content is not valid UTF-8")
		}
		if got["total_lines"] != float64(lineCount) {
			t.Errorf("total_lines = %v, want %d", got["total_lines"], lineCount)
		}
		wantEndLine := 1 + strings.Count(content[:len(content)-1], "\n")
		if got["end_line"] != float64(wantEndLine) {
			t.Errorf("end_line = %v, want exact returned line count %d", got["end_line"], wantEndLine)
		}

		// Reading a small line range beyond the 256KiB offset succeeds without truncation.
		tail, runErr := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{
			"path":       "large_utf8.txt",
			"start_line": lineCount - 1,
			"end_line":   lineCount,
		})
		if runErr != nil {
			t.Fatalf("read tail range failed: %v", runErr)
		}
		if tail["truncated"] != false {
			t.Errorf("tail truncated = %v, want false", tail["truncated"])
		}
		tailContent, _ := tail["content"].(string)
		if !strings.Contains(tailContent, fmt.Sprintf("%04d:", lineCount)) {
			t.Errorf("tail content missing final line: %q", tailContent)
		}
	})

	t.Run("256KiB truncation on single-line file without newlines", func(t *testing.T) {
		t.Parallel()

		singleLine := strings.Repeat("a", tools.MaxReadBytes+100)
		writeHostFile(t, filepath.Join(workDir, "single_long_line.txt"), []byte(singleLine), 0o644)

		got, runErr := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "single_long_line.txt"})
		if runErr != nil {
			t.Fatalf("read single_long_line.txt failed: %v", runErr)
		}
		content, _ := got["content"].(string)
		if len(content) != tools.MaxReadBytes {
			t.Fatalf("len(content) = %d, want %d", len(content), tools.MaxReadBytes)
		}
		if got["start_line"] != float64(1) || got["end_line"] != float64(1) || got["total_lines"] != float64(1) || got["truncated"] != true {
			t.Fatalf("unexpected single-line metadata: %#v", got)
		}
	})
}

func TestReadToolErrors(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workDir := filepath.Join(parent, "work")
	if err := os.MkdirAll(filepath.Join(workDir, "subdir"), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	outsideFile := filepath.Join(parent, "outside.txt")
	writeHostFile(t, outsideFile, []byte("outside"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "nul.bin"), []byte("hello\x00world"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "invalid_utf8.bin"), []byte{0xff, 0xfe, 0xfd}, 0o644)
	writeHostFile(t, filepath.Join(workDir, "short.txt"), []byte("one\ntwo\n"), 0o644)
	writeHostFile(t, filepath.Join(workDir, "empty.txt"), nil, 0o644)

	fsys := mustWorkDirFS(t, workDir)
	readDef, err := tools.NewReadTool(fsys)
	if err != nil {
		t.Fatalf("NewReadTool failed: %v", err)
	}

	cases := []struct {
		name    string
		args    map[string]any
		wantErr error
	}{
		{name: "directory subdir", args: map[string]any{"path": "subdir"}, wantErr: tools.ErrIsDirectory},
		{name: "workspace root dir", args: map[string]any{"path": "."}, wantErr: tools.ErrIsDirectory},
		{name: "binary with nul byte", args: map[string]any{"path": "nul.bin"}, wantErr: tools.ErrBinaryFile},
		{name: "binary invalid utf8", args: map[string]any{"path": "invalid_utf8.bin"}, wantErr: tools.ErrBinaryFile},
		{name: "missing file", args: map[string]any{"path": "missing.txt"}, wantErr: fs.ErrNotExist},
		{name: "dotdot outside", args: map[string]any{"path": "../outside.txt"}, wantErr: tools.ErrPathOutsideRoot},
		{name: "absolute outside", args: map[string]any{"path": outsideFile}, wantErr: tools.ErrPathOutsideRoot},
		{name: "empty path", args: map[string]any{"path": ""}, wantErr: tools.ErrInvalidPath},
		{name: "negative start_line", args: map[string]any{"path": "short.txt", "start_line": -1}, wantErr: tools.ErrInvalidLineRange},
		{name: "negative end_line", args: map[string]any{"path": "short.txt", "end_line": -2}, wantErr: tools.ErrInvalidLineRange},
		{name: "end before start", args: map[string]any{"path": "short.txt", "start_line": 3, "end_line": 2}, wantErr: tools.ErrInvalidLineRange},
		{name: "start exceeds total lines", args: map[string]any{"path": "short.txt", "start_line": 3}, wantErr: tools.ErrInvalidLineRange},
		{name: "start_line on empty file", args: map[string]any{"path": "empty.txt", "start_line": 1}, wantErr: tools.ErrInvalidLineRange},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, runErr := runADKTool(t, t.Context(), readDef.ADKTool, tc.args)
			if !errors.Is(runErr, tc.wantErr) {
				t.Fatalf("read(%v) err = %v, want %v", tc.args, runErr, tc.wantErr)
			}
		})
	}

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, runErr := runADKTool(t, ctx, readDef.ADKTool, map[string]any{"path": "short.txt"})
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("read with cancelled ctx err = %v, want %v", runErr, context.Canceled)
		}
	})
}

func TestWriteToolSuccessAndErrors(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workDir := filepath.Join(parent, "work")
	if err := os.MkdirAll(filepath.Join(workDir, "existing_dir"), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	outsideFile := filepath.Join(parent, "outside.txt")

	fsys := mustWorkDirFS(t, workDir)
	writeDef, err := tools.NewWriteTool(fsys)
	if err != nil {
		t.Fatalf("NewWriteTool failed: %v", err)
	}

	// Create new file with nested parent directories.
	got, err := runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{
		"path":    "deep/nested/new.txt",
		"content": "hello\nworld\n",
	})
	if err != nil {
		t.Fatalf("write new file failed: %v", err)
	}
	if got["created"] != true || got["bytes_written"] != float64(len("hello\nworld\n")) {
		t.Fatalf("unexpected write new result: %#v", got)
	}
	diskData, err := os.ReadFile(filepath.Join(workDir, "deep", "nested", "new.txt"))
	if err != nil || string(diskData) != "hello\nworld\n" {
		t.Fatalf("disk content = (%q, %v), want hello\\nworld\\n", string(diskData), err)
	}

	// Overwrite existing file preserving mode & 0o777 (e.g. executable script).
	scriptPath := filepath.Join(workDir, "run.sh")
	writeHostFile(t, scriptPath, []byte("#!/bin/sh\necho old\n"), 0o755)
	got, err = runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{
		"path":    scriptPath, // workspace-internal absolute path
		"content": "#!/bin/sh\necho new\n",
	})
	if err != nil {
		t.Fatalf("write overwrite via abs path failed: %v", err)
	}
	if got["created"] != false {
		t.Errorf("overwrite created = %v, want false", got["created"])
	}
	scriptInfo, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("Stat script failed: %v", err)
	}
	if scriptInfo.Mode().Perm() != 0o755 {
		t.Errorf("overwritten script perm = %04o, want 0755", scriptInfo.Mode().Perm())
	}

	// Write empty content.
	got, err = runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{
		"path":    "empty.txt",
		"content": "",
	})
	if err != nil {
		t.Fatalf("write empty content failed: %v", err)
	}
	if got["bytes_written"] != float64(0) || got["created"] != true {
		t.Errorf("unexpected empty write result: %#v", got)
	}

	// Error cases.
	errorCases := []struct {
		name    string
		args    map[string]any
		wantErr error
	}{
		{name: "directory target", args: map[string]any{"path": "existing_dir", "content": "x"}, wantErr: tools.ErrIsDirectory},
		{name: "workspace root dir", args: map[string]any{"path": ".", "content": "x"}, wantErr: tools.ErrIsDirectory},
		{name: "dotdot outside", args: map[string]any{"path": "../outside.txt", "content": "x"}, wantErr: tools.ErrPathOutsideRoot},
		{name: "absolute outside", args: map[string]any{"path": outsideFile, "content": "x"}, wantErr: tools.ErrPathOutsideRoot},
		{name: "empty path", args: map[string]any{"path": "", "content": "x"}, wantErr: tools.ErrInvalidPath},
		{name: "nul byte in content", args: map[string]any{"path": "nul.txt", "content": "bad\x00content"}, wantErr: tools.ErrBinaryFile},
		{name: "oversized content", args: map[string]any{"path": "huge.txt", "content": strings.Repeat("a", int(tools.MaxFileBytes)+1)}, wantErr: tools.ErrFileTooLarge},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, runErr := runADKTool(t, t.Context(), writeDef.ADKTool, tc.args)
			if !errors.Is(runErr, tc.wantErr) {
				t.Fatalf("write(%s) err = %v, want %v", tc.name, runErr, tc.wantErr)
			}
		})
	}

	if _, statErr := os.Stat(outsideFile); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("outside file should not have been created, stat err = %v", statErr)
	}

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, runErr := runADKTool(t, ctx, writeDef.ADKTool, map[string]any{"path": "cancel.txt", "content": "x"})
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("write with cancelled ctx err = %v, want %v", runErr, context.Canceled)
		}
	})
}

func TestEditToolSuccessPermissionsAndErrors(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	workDir := filepath.Join(parent, "work")
	if err := os.MkdirAll(filepath.Join(workDir, "subdir"), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	outsideFile := filepath.Join(parent, "outside.txt")
	writeHostFile(t, outsideFile, []byte("foo"), 0o644)

	fsys := mustWorkDirFS(t, workDir)
	editDef, err := tools.NewEditTool(fsys)
	if err != nil {
		t.Fatalf("NewEditTool failed: %v", err)
	}

	t.Run("single replacement preserves mode & 0o777", func(t *testing.T) {
		t.Parallel()

		for _, perm := range []fs.FileMode{0o755, 0o600, 0o640} {
			name := fmt.Sprintf("script_%o.sh", perm)
			fullPath := filepath.Join(workDir, name)
			writeHostFile(t, fullPath, []byte("hello world\n"), perm)

			got, runErr := runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
				"path":     name,
				"old_text": "world",
				"new_text": "hanaakari",
			})
			if runErr != nil {
				t.Fatalf("edit(%s) failed: %v", name, runErr)
			}
			if got["replacements"] != float64(1) {
				t.Errorf("edit(%s) replacements = %v, want 1", name, got["replacements"])
			}
			data, readErr := os.ReadFile(fullPath)
			if readErr != nil || string(data) != "hello hanaakari\n" {
				t.Errorf("edit(%s) content = (%q, %v), want hello hanaakari\\n", name, string(data), readErr)
			}
			info, statErr := os.Stat(fullPath)
			if statErr != nil {
				t.Fatalf("Stat(%s) failed: %v", name, statErr)
			}
			if info.Mode().Perm() != perm {
				t.Errorf("edit(%s) perm = %04o, want %04o", name, info.Mode().Perm(), perm)
			}
		}
	})

	t.Run("replace_all false rejects multiple matches without modifying file", func(t *testing.T) {
		t.Parallel()

		fullPath := filepath.Join(workDir, "multi_fail.txt")
		original := "foo bar foo baz foo\n"
		writeHostFile(t, fullPath, []byte(original), 0o644)

		_, runErr := runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
			"path":        "multi_fail.txt",
			"old_text":    "foo",
			"new_text":    "qux",
			"replace_all": false,
		})
		if !errors.Is(runErr, tools.ErrEditMultipleMatches) {
			t.Fatalf("edit multi with replace_all=false err = %v, want %v", runErr, tools.ErrEditMultipleMatches)
		}
		data, readErr := os.ReadFile(fullPath)
		if readErr != nil || string(data) != original {
			t.Fatalf("file was modified on failed edit: (%q, %v)", string(data), readErr)
		}
	})

	t.Run("replace_all true replaces every occurrence and supports workspace abs path and deletion", func(t *testing.T) {
		t.Parallel()

		fullPath := filepath.Join(workDir, "multi_ok.txt")
		writeHostFile(t, fullPath, []byte("foo bar foo baz foo\n"), 0o644)

		got, runErr := runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
			"path":        fullPath,
			"old_text":    "foo",
			"new_text":    "qux",
			"replace_all": true,
		})
		if runErr != nil {
			t.Fatalf("edit replace_all=true failed: %v", runErr)
		}
		if got["replacements"] != float64(3) {
			t.Errorf("replacements = %v, want 3", got["replacements"])
		}
		data, readErr := os.ReadFile(fullPath)
		if readErr != nil || string(data) != "qux bar qux baz qux\n" {
			t.Fatalf("content = (%q, %v)", string(data), readErr)
		}

		// Delete text by setting new_text="".
		got, runErr = runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
			"path":     "multi_ok.txt",
			"old_text": " bar",
			"new_text": "",
		})
		if runErr != nil {
			t.Fatalf("edit deletion failed: %v", runErr)
		}
		if got["replacements"] != float64(1) {
			t.Errorf("deletion replacements = %v, want 1", got["replacements"])
		}
		data, readErr = os.ReadFile(fullPath)
		if readErr != nil || string(data) != "qux qux baz qux\n" {
			t.Fatalf("content after deletion = (%q, %v)", string(data), readErr)
		}
	})

	t.Run("concurrent edits on same file do not lose updates", func(t *testing.T) {
		t.Parallel()

		fullPath := filepath.Join(workDir, "concurrent_edit.txt")
		writeHostFile(t, fullPath, []byte("slot_0=old\nslot_1=old\nslot_2=old\nslot_3=old\n"), 0o644)

		var wg sync.WaitGroup
		for i := range 4 {
			idx := i
			wg.Go(func() {
				_, runErr := runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
					"path":     "concurrent_edit.txt",
					"old_text": fmt.Sprintf("slot_%d=old", idx),
					"new_text": fmt.Sprintf("slot_%d=new", idx),
				})
				if runErr != nil {
					t.Errorf("concurrent edit slot_%d failed: %v", idx, runErr)
				}
			})
		}
		wg.Wait()

		data, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			t.Fatalf("ReadFile failed: %v", readErr)
		}
		want := "slot_0=new\nslot_1=new\nslot_2=new\nslot_3=new\n"
		if string(data) != want {
			t.Fatalf("concurrent_edit.txt = %q, want %q (lost update detected)", string(data), want)
		}
	})

	t.Run("replace_all amplification DoS rejected before allocation", func(t *testing.T) {
		t.Parallel()

		// 32 KiB of "a" expanded by 1 KiB per match => ~32 MiB > MaxFileBytes (16 MiB).
		fullPath := filepath.Join(workDir, "amplify.txt")
		writeHostFile(t, fullPath, bytes.Repeat([]byte("a"), 32*1024), 0o644)

		_, runErr := runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
			"path":        "amplify.txt",
			"old_text":    "a",
			"new_text":    strings.Repeat("b", 1024),
			"replace_all": true,
		})
		if !errors.Is(runErr, tools.ErrFileTooLarge) {
			t.Fatalf("replace_all amplification err = %v, want %v", runErr, tools.ErrFileTooLarge)
		}
	})

	t.Run("error cases", func(t *testing.T) {
		t.Parallel()

		writeHostFile(t, filepath.Join(workDir, "sample.txt"), []byte("hello world"), 0o644)
		writeHostFile(t, filepath.Join(workDir, "bin.dat"), []byte("abc\x00def"), 0o644)

		cases := []struct {
			name    string
			args    map[string]any
			wantErr error
		}{
			{
				name:    "target not found",
				args:    map[string]any{"path": "sample.txt", "old_text": "missing", "new_text": "x"},
				wantErr: tools.ErrEditTargetNotFound,
			},
			{
				name:    "empty old_text",
				args:    map[string]any{"path": "sample.txt", "old_text": "", "new_text": "x"},
				wantErr: tools.ErrInvalidEdit,
			},
			{
				name:    "identical old_text and new_text",
				args:    map[string]any{"path": "sample.txt", "old_text": "hello", "new_text": "hello"},
				wantErr: tools.ErrInvalidEdit,
			},
			{
				name:    "nul byte in new_text",
				args:    map[string]any{"path": "sample.txt", "old_text": "hello", "new_text": "he\x00lo"},
				wantErr: tools.ErrBinaryFile,
			},
			{
				name:    "missing file",
				args:    map[string]any{"path": "missing.txt", "old_text": "a", "new_text": "b"},
				wantErr: fs.ErrNotExist,
			},
			{
				name:    "directory target",
				args:    map[string]any{"path": "subdir", "old_text": "a", "new_text": "b"},
				wantErr: tools.ErrIsDirectory,
			},
			{
				name:    "binary file",
				args:    map[string]any{"path": "bin.dat", "old_text": "abc", "new_text": "xyz"},
				wantErr: tools.ErrBinaryFile,
			},
			{
				name:    "dotdot outside",
				args:    map[string]any{"path": "../outside.txt", "old_text": "foo", "new_text": "bar"},
				wantErr: tools.ErrPathOutsideRoot,
			},
			{
				name:    "absolute outside",
				args:    map[string]any{"path": outsideFile, "old_text": "foo", "new_text": "bar"},
				wantErr: tools.ErrPathOutsideRoot,
			},
			{
				name:    "empty path",
				args:    map[string]any{"path": "", "old_text": "a", "new_text": "b"},
				wantErr: tools.ErrInvalidPath,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, runErr := runADKTool(t, t.Context(), editDef.ADKTool, tc.args)
				if !errors.Is(runErr, tc.wantErr) {
					t.Fatalf("edit(%v) err = %v, want %v", tc.args, runErr, tc.wantErr)
				}
			})
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, runErr := runADKTool(t, ctx, editDef.ADKTool, map[string]any{
			"path":     "sample.txt",
			"old_text": "hello",
			"new_text": "hi",
		})
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("edit with cancelled ctx err = %v, want %v", runErr, context.Canceled)
		}
	})
}

// stubFS verifies that read, write, and edit depend solely on the 5-method tools.FS seam
// (ready for zero-modification swap to E2-1 RootFS), mask special mode bits to mode & 0o777,
// and reject oversized or non-regular files at the tool layer before reading.
type stubFS struct {
	mu            sync.Mutex
	files         map[string]stubEntry
	lastWritePerm fs.FileMode
	readCalls     int
	closed        bool
}

type stubEntry struct {
	data         []byte
	mode         fs.FileMode
	overrideSize int64
}

type stubFileInfo struct {
	name string
	size int64
	mode fs.FileMode
}

func (s stubFileInfo) Name() string       { return s.name }
func (s stubFileInfo) Size() int64        { return s.size }
func (s stubFileInfo) Mode() fs.FileMode  { return s.mode }
func (s stubFileInfo) ModTime() time.Time { return time.Time{} }
func (s stubFileInfo) IsDir() bool        { return s.mode.IsDir() }
func (s stubFileInfo) Sys() any           { return nil }

func (s *stubFS) ReadFile(path string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.readCalls++
	if s.closed {
		return nil, tools.ErrFSClosed
	}
	e, ok := s.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(e.data), nil
}

func (s *stubFS) WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return tools.ErrFSClosed
	}
	s.lastWritePerm = perm
	if s.files == nil {
		s.files = make(map[string]stubEntry)
	}
	s.files[path] = stubEntry{data: slices.Clone(data), mode: perm}
	return nil
}

func (s *stubFS) Stat(path string) (fs.FileInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, tools.ErrFSClosed
	}
	e, ok := s.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	size := int64(len(e.data))
	if e.overrideSize > 0 {
		size = e.overrideSize
	}
	return stubFileInfo{name: filepath.Base(path), size: size, mode: e.mode}, nil
}

func (s *stubFS) ReadDir(_ string) ([]fs.DirEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, tools.ErrFSClosed
	}
	return nil, nil
}

func (s *stubFS) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true
	return nil
}

func TestFileToolsCustomFSSeamModeMaskAndLimits(t *testing.T) {
	t.Parallel()

	fsys := &stubFS{
		files: map[string]stubEntry{
			"special.sh": {
				data: []byte("echo old\n"),
				mode: fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky | 0o755,
			},
			"pipe.fifo": {
				mode: fs.ModeNamedPipe | 0o644,
			},
			"gigantic.log": {
				mode:         0o644,
				overrideSize: tools.MaxFileBytes + 1,
			},
		},
	}

	readDef, err := tools.NewReadTool(fsys)
	if err != nil {
		t.Fatalf("NewReadTool failed: %v", err)
	}
	writeDef, err := tools.NewWriteTool(fsys)
	if err != nil {
		t.Fatalf("NewWriteTool failed: %v", err)
	}
	editDef, err := tools.NewEditTool(fsys)
	if err != nil {
		t.Fatalf("NewEditTool failed: %v", err)
	}

	// Non-regular and oversized files must be rejected BEFORE ReadFile is ever called.
	if _, err = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "pipe.fifo"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("read(pipe.fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{"path": "pipe.fifo", "content": "x"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("write(pipe.fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{"path": "pipe.fifo", "old_text": "a", "new_text": "b"}); !errors.Is(err, tools.ErrNotRegularFile) {
		t.Fatalf("edit(pipe.fifo) err = %v, want %v", err, tools.ErrNotRegularFile)
	}
	if _, err = runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "gigantic.log"}); !errors.Is(err, tools.ErrFileTooLarge) {
		t.Fatalf("read(gigantic.log) err = %v, want %v", err, tools.ErrFileTooLarge)
	}
	if _, err = runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{"path": "gigantic.log", "old_text": "a", "new_text": "b"}); !errors.Is(err, tools.ErrFileTooLarge) {
		t.Fatalf("edit(gigantic.log) err = %v, want %v", err, tools.ErrFileTooLarge)
	}
	if fsys.readCalls != 0 {
		t.Fatalf("ReadFile was called %d times for rejected non-regular/oversized files, want 0", fsys.readCalls)
	}

	// Edit must pass mode & 0o777 (stripping setuid/setgid/sticky) to WriteFileAtomic.
	if _, err = runADKTool(t, t.Context(), editDef.ADKTool, map[string]any{
		"path":     "special.sh",
		"old_text": "old",
		"new_text": "new",
	}); err != nil {
		t.Fatalf("edit on stubFS failed: %v", err)
	}
	if fsys.lastWritePerm != 0o755 {
		t.Fatalf("edit passed perm = %v (%04o), want 0755 (mode & 0o777)", fsys.lastWritePerm, fsys.lastWritePerm)
	}

	// Read back through the same custom FS.
	got, err := runADKTool(t, t.Context(), readDef.ADKTool, map[string]any{"path": "special.sh"})
	if err != nil {
		t.Fatalf("read on stubFS failed: %v", err)
	}
	if got["content"] != "echo new\n" {
		t.Fatalf("read content = %q, want %q", got["content"], "echo new\n")
	}

	// Write a brand-new file through the same custom FS.
	if _, err = runADKTool(t, t.Context(), writeDef.ADKTool, map[string]any{
		"path":    "brand_new.txt",
		"content": "created via seam",
	}); err != nil {
		t.Fatalf("write on stubFS failed: %v", err)
	}
	if fsys.lastWritePerm != 0o644 {
		t.Fatalf("write new file perm = %04o, want 0644", fsys.lastWritePerm)
	}
}
