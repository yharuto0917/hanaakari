package tools

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// MaxFileBytes is the maximum file size (16 MiB) accepted by file tools and workDirFS.ReadFile
	// to prevent out-of-memory exhaustion from oversized files or replace_all amplification.
	MaxFileBytes int64 = 16 * 1024 * 1024

	defaultFilePerm       fs.FileMode = 0o644
	defaultDirPerm        fs.FileMode = 0o750
	maxTempCreateAttempts             = 32
	maxSymlinkDepth                   = 40
)

// Sentinel errors returned by filesystem boundary operations.
var (
	// ErrInvalidPath indicates that a provided path is empty, malformed, or unresolvable.
	ErrInvalidPath = errors.New("tools: invalid path")
	// ErrPathOutsideRoot indicates that a path escapes or falls outside the allowed filesystem root.
	ErrPathOutsideRoot = errors.New("tools: path is outside allowed root")
	// ErrFSClosed indicates that an operation was attempted on a closed [FS].
	ErrFSClosed = errors.New("tools: filesystem is closed")
	// ErrIsDirectory indicates that a file-only operation targeted a directory.
	ErrIsDirectory = errors.New("tools: path is a directory")
	// ErrNotRegularFile indicates that a file-only operation targeted a non-regular file (such as a FIFO or device).
	ErrNotRegularFile = errors.New("tools: path is not a regular file")
	// ErrFileTooLarge indicates that a file or edit output exceeds [MaxFileBytes].
	ErrFileTooLarge = errors.New("tools: file exceeds maximum allowed size")
)

// FS defines the unified 5-method filesystem boundary used by file tools.
//
// Path normalization, root routing, metadata guards, parent directory creation,
// and atomic temp-file replacement are encapsulated inside FS implementations
// so callers (read, write, edit) can switch from the single-workDir baseline
// to an os.Root-backed implementation without modification.
type FS interface {
	ReadFile(path string) ([]byte, error)
	WriteFileAtomic(path string, data []byte, perm fs.FileMode) error
	Stat(path string) (fs.FileInfo, error)
	ReadDir(path string) ([]fs.DirEntry, error)
	Close() error
}

type workDirFS struct {
	mu       sync.RWMutex
	closed   bool
	absRoot  string
	realRoot string
}

// NewWorkDirFS creates a baseline [FS] confined to a single existing workDir.
// Relative paths and absolute paths inside workDir are normalized; traversal
// outside workDir, outside absolute paths, and escaping symlinks are rejected
// with [ErrPathOutsideRoot].
func NewWorkDirFS(workDir string) (FS, error) {
	if err := validateRawPath(workDir); err != nil {
		return nil, fmt.Errorf("%w: workDir", err)
	}

	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve workDir %q: %w", ErrInvalidPath, workDir, err)
	}
	absRoot = filepath.Clean(absRoot)

	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: stat workDir %q: %w", ErrInvalidPath, workDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: workDir %q is not a directory", ErrInvalidPath, workDir)
	}

	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: evaluate symlinks for workDir %q: %w", ErrInvalidPath, workDir, err)
	}
	realRoot = filepath.Clean(realRoot)

	return &workDirFS{
		absRoot:  absRoot,
		realRoot: realRoot,
	}, nil
}

// ReadFile reads the entire regular file at path within workDir.
func (w *workDirFS) ReadFile(path string) ([]byte, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.closed {
		return nil, ErrFSClosed
	}
	resolved, err := w.resolvePath(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("stat %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %q", ErrIsDirectory, path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q", ErrNotRegularFile, path)
	}
	if info.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, path, info.Size(), MaxFileBytes)
	}

	data, err := os.ReadFile(resolved) //nolint:gosec // resolved is boundary-checked within w.realRoot and verified as a bounded regular file.
	if err != nil {
		return nil, fmt.Errorf("read file %q: %w", path, err)
	}
	if int64(len(data)) > MaxFileBytes {
		return nil, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, path, len(data), MaxFileBytes)
	}
	return data, nil
}

// WriteFileAtomic creates parent directories if needed and atomically replaces path via a same-directory temp file.
func (w *workDirFS) WriteFileAtomic(path string, data []byte, perm fs.FileMode) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return ErrFSClosed
	}
	resolved, err := w.resolvePath(path)
	if err != nil {
		return err
	}
	if resolved == w.realRoot || hasTrailingPathSeparator(path) {
		return fmt.Errorf("%w: %q", ErrIsDirectory, path)
	}
	if info, statErr := os.Stat(resolved); statErr == nil {
		if info.IsDir() {
			return fmt.Errorf("%w: %q", ErrIsDirectory, path)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: %q", ErrNotRegularFile, path)
		}
	}

	mode := normalizeFilePerm(perm)
	parentDir := filepath.Dir(resolved)
	if _, ok := relWithin(w.realRoot, parentDir); !ok {
		return fmt.Errorf("%w: %q", ErrPathOutsideRoot, path)
	}
	if err = os.MkdirAll(parentDir, defaultDirPerm); err != nil {
		return fmt.Errorf("create parent directories for %q: %w", path, err)
	}

	tmpFile, tmpPath, err := createTempFile(parentDir, mode)
	if err != nil {
		return fmt.Errorf("create temp file for %q: %w", path, err)
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	if err = tmpFile.Chmod(mode); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp file for %q: %w", path, err)
	}
	if _, err = tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp file for %q: %w", path, err)
	}
	if err = tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp file for %q: %w", path, err)
	}
	if err = os.Rename(tmpPath, resolved); err != nil {
		return fmt.Errorf("rename temp file to %q: %w", path, err)
	}
	renamed = true
	return nil
}

// Stat returns file metadata for path within workDir.
func (w *workDirFS) Stat(path string) (fs.FileInfo, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.closed {
		return nil, ErrFSClosed
	}
	resolved, err := w.resolvePath(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("stat %q: %w", path, err)
	}
	return info, nil
}

// ReadDir reads the directory entries at path within workDir.
func (w *workDirFS) ReadDir(path string) ([]fs.DirEntry, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.closed {
		return nil, ErrFSClosed
	}
	resolved, err := w.resolvePath(path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return nil, fmt.Errorf("read dir %q: %w", path, err)
	}
	return entries, nil
}

// Close marks the filesystem closed; subsequent operations fail with [ErrFSClosed]. Close is idempotent.
func (w *workDirFS) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.closed = true
	return nil
}

func (w *workDirFS) resolvePath(raw string) (string, error) {
	if err := validateRawPath(raw); err != nil {
		return "", err
	}

	parts, err := w.initialParts(raw)
	if err != nil {
		return "", err
	}

	resolved, err := w.resolveWithinRealRoot(raw, parts)
	if err != nil {
		return "", err
	}

	if hasTrailingPathSeparator(raw) {
		if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
			return "", fmt.Errorf("%w: %q is not a directory", ErrInvalidPath, raw)
		}
	}
	return resolved, nil
}

func (w *workDirFS) initialParts(raw string) ([]string, error) {
	if isAbsoluteOrRooted(raw) {
		if suffix, ok := absSuffix(w.absRoot, raw); ok {
			return splitRawParts(suffix), nil
		}
		if suffix, ok := absSuffix(w.realRoot, raw); ok {
			return splitRawParts(suffix), nil
		}
		clean := filepath.Clean(raw)
		if rel, ok := relWithin(w.absRoot, clean); ok {
			return splitRawParts(rel), nil
		}
		if rel, ok := relWithin(w.realRoot, clean); ok {
			return splitRawParts(rel), nil
		}
		return nil, fmt.Errorf("%w: %q", ErrPathOutsideRoot, raw)
	}

	// Preserve raw components (without pre-collapsing dir_symlink/..) so symlink
	// traversal follows POSIX semantics while still enforcing root confinement.
	return splitRawParts(raw), nil
}

func (w *workDirFS) resolveWithinRealRoot(raw string, initial []string) (string, error) {
	cur := w.realRoot
	parts := make([]string, len(initial))
	copy(parts, initial)
	symlinkCount := 0
	missing := false

	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]

		switch part {
		case "", ".":
			continue
		case "..":
			if cur == w.realRoot {
				return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, raw)
			}
			cur = filepath.Dir(cur)
			if _, ok := relWithin(w.realRoot, cur); !ok {
				return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, raw)
			}
			if _, statErr := os.Lstat(cur); statErr == nil {
				missing = false
			}
			continue
		}

		next := filepath.Join(cur, part)
		if missing {
			cur = next
			continue
		}

		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			cur = next
			missing = true
			continue
		}
		if err != nil {
			return "", fmt.Errorf("inspect path %q: %w", raw, err)
		}

		if info.Mode()&fs.ModeSymlink == 0 {
			cur = next
			continue
		}

		symlinkCount++
		if symlinkCount > maxSymlinkDepth {
			return "", fmt.Errorf("%w: too many symlinks resolving %q", ErrInvalidPath, raw)
		}

		target, err := os.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("read symlink %q: %w", raw, err)
		}

		var expanded []string
		if isAbsoluteOrRooted(target) {
			targetParts, relErr := w.initialParts(target)
			if relErr != nil {
				return "", fmt.Errorf("%w: symlink in %q points outside root", ErrPathOutsideRoot, raw)
			}
			cur = w.realRoot
			expanded = targetParts
		} else {
			expanded = splitRawParts(target)
		}
		parts = append(expanded, parts...)
	}

	if _, ok := relWithin(w.realRoot, cur); !ok {
		return "", fmt.Errorf("%w: %q", ErrPathOutsideRoot, raw)
	}
	return cur, nil
}

func validateRawPath(raw string) error {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%w: path must not be empty", ErrInvalidPath)
	}
	if !utf8.ValidString(raw) {
		return fmt.Errorf("%w: path must be valid UTF-8", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return fmt.Errorf("%w: path must not contain NUL bytes", ErrInvalidPath)
	}
	return nil
}

func isAbsoluteOrRooted(p string) bool {
	if filepath.IsAbs(p) || filepath.VolumeName(p) != "" {
		return true
	}
	return strings.HasPrefix(p, "/") || (filepath.Separator != '/' && strings.HasPrefix(p, string(filepath.Separator)))
}

func hasTrailingPathSeparator(p string) bool {
	if p == "" {
		return false
	}
	last := p[len(p)-1]
	return last == '/' || (filepath.Separator != '/' && last == byte(filepath.Separator))
}

func absSuffix(root, raw string) (string, bool) {
	if raw == root {
		return ".", true
	}
	prefix := root + string(filepath.Separator)
	if strings.HasPrefix(raw, prefix) {
		return raw[len(prefix):], true
	}
	return "", false
}

func relWithin(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil || isEscapingRel(rel) {
		return "", false
	}
	return rel, true
}

func isEscapingRel(rel string) bool {
	if rel == ".." || isAbsoluteOrRooted(rel) {
		return true
	}
	return strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.HasPrefix(rel, "../")
}

func splitRawParts(raw string) []string {
	if raw == "" || raw == "." {
		return nil
	}
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || (filepath.Separator != '/' && r == filepath.Separator)
	})
}

func normalizeFilePerm(perm fs.FileMode) fs.FileMode {
	mode := perm & fs.ModePerm
	if mode == 0 {
		return defaultFilePerm
	}
	return mode
}

func createTempFile(dir string, perm fs.FileMode) (*os.File, string, error) {
	var buf [8]byte
	for range maxTempCreateAttempts {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, "", fmt.Errorf("generate temp filename: %w", err)
		}
		tmpPath := filepath.Join(dir, ".hanaakari-tmp-"+hex.EncodeToString(buf[:]))
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm) //nolint:gosec // tmpPath is inside boundary-validated parent directory.
		if err == nil {
			return f, tmpPath, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return nil, "", err
	}
	return nil, "", fmt.Errorf("exhausted %d attempts to create temp file in %q", maxTempCreateAttempts, dir)
}
