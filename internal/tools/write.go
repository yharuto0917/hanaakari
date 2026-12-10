package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
)

// WriteInput defines the arguments for the built-in write tool.
type WriteInput struct {
	Path    string `json:"path" jsonschema:"Path to the file to write, relative to the workspace or an absolute path within the workspace."`
	Content string `json:"content" jsonschema:"Full UTF-8 text content to write to the file."`
}

// WriteOutput defines the structured result returned by the built-in write tool.
type WriteOutput struct {
	Path         string `json:"path"`
	BytesWritten int    `json:"bytes_written"`
	Created      bool   `json:"created"`
}

// NewWriteTool constructs the built-in write tool backed by fsys.
func NewWriteTool(fsys FS) (Definition, error) {
	if fsys == nil {
		return Definition{}, fmt.Errorf("%w: filesystem must not be nil", ErrInvalidTool)
	}
	return NewCustom(
		"write",
		"Atomically write UTF-8 text to a file within the workspace, creating parent directories if needed.",
		RiskWrite,
		func(ctx context.Context, in WriteInput) (WriteOutput, error) {
			return executeWrite(ctx, fsys, in)
		},
	)
}

func executeWrite(ctx context.Context, fsys FS, in WriteInput) (WriteOutput, error) {
	if err := ctx.Err(); err != nil {
		return WriteOutput{}, err
	}
	if err := validateRawPath(in.Path); err != nil {
		return WriteOutput{}, err
	}

	data := []byte(in.Content)
	if int64(len(data)) > MaxFileBytes {
		return WriteOutput{}, fmt.Errorf("%w: content for %q (%d bytes > %d bytes)", ErrFileTooLarge, in.Path, len(data), MaxFileBytes)
	}
	if isBinaryData(data) {
		return WriteOutput{}, fmt.Errorf("%w: content for %q must be valid UTF-8 text without NUL bytes", ErrBinaryFile, in.Path)
	}

	perm := defaultFilePerm
	created := false

	info, err := fsys.Stat(in.Path)
	switch {
	case err == nil:
		if info.IsDir() {
			return WriteOutput{}, fmt.Errorf("%w: %q", ErrIsDirectory, in.Path)
		}
		if !info.Mode().IsRegular() {
			return WriteOutput{}, fmt.Errorf("%w: %q", ErrNotRegularFile, in.Path)
		}
		perm = normalizeFilePerm(info.Mode())
	case errors.Is(err, fs.ErrNotExist):
		created = true
	default:
		return WriteOutput{}, err
	}

	if err = fsys.WriteFileAtomic(in.Path, data, perm); err != nil {
		return WriteOutput{}, err
	}

	return WriteOutput{
		Path:         in.Path,
		BytesWritten: len(data),
		Created:      created,
	}, nil
}
