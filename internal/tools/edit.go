package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Sentinel errors returned by the built-in edit tool.
var (
	// ErrInvalidEdit indicates that edit arguments are invalid (such as empty old_text or no-op replacement).
	ErrInvalidEdit = errors.New("tools: invalid edit input")
	// ErrEditTargetNotFound indicates that old_text was not found in the target file.
	ErrEditTargetNotFound = errors.New("tools: edit target not found")
	// ErrEditMultipleMatches indicates that old_text matched multiple times while replace_all was false.
	ErrEditMultipleMatches = errors.New("tools: edit target matches multiple locations")
)

// EditInput defines the arguments for the built-in edit tool.
type EditInput struct {
	Path       string `json:"path" jsonschema:"Path to the existing file to edit, relative to the workspace or an absolute path within the workspace."`
	OldText    string `json:"old_text" jsonschema:"Exact text to find and replace. Must not be empty."`
	NewText    string `json:"new_text" jsonschema:"Replacement text to substitute for old_text."`
	ReplaceAll bool   `json:"replace_all,omitempty" jsonschema:"When true, replace all occurrences of old_text. When false, fail if old_text matches more than once."`
}

// EditOutput defines the structured result returned by the built-in edit tool.
type EditOutput struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
}

// NewEditTool constructs the built-in edit tool backed by fsys.
// Concurrent edit calls on the returned tool are serialized to prevent lost updates
// during read-modify-write sequences.
func NewEditTool(fsys FS) (Definition, error) {
	if fsys == nil {
		return Definition{}, fmt.Errorf("%w: filesystem must not be nil", ErrInvalidTool)
	}
	var mu sync.Mutex
	return NewCustom(
		"edit",
		"Replace exact text in an existing workspace file atomically while preserving file permissions.",
		RiskWrite,
		func(ctx context.Context, in EditInput) (EditOutput, error) {
			if err := ctx.Err(); err != nil {
				return EditOutput{}, err
			}
			mu.Lock()
			defer mu.Unlock()
			return executeEdit(ctx, fsys, in)
		},
	)
}

func executeEdit(ctx context.Context, fsys FS, in EditInput) (EditOutput, error) {
	if err := ctx.Err(); err != nil {
		return EditOutput{}, err
	}
	if err := validateRawPath(in.Path); err != nil {
		return EditOutput{}, err
	}
	if in.OldText == "" {
		return EditOutput{}, fmt.Errorf("%w: old_text must not be empty", ErrInvalidEdit)
	}
	if in.OldText == in.NewText {
		return EditOutput{}, fmt.Errorf("%w: new_text must differ from old_text", ErrInvalidEdit)
	}
	if isBinaryData([]byte(in.OldText)) || isBinaryData([]byte(in.NewText)) {
		return EditOutput{}, fmt.Errorf("%w: edit text must be valid UTF-8 without NUL bytes", ErrBinaryFile)
	}

	info, err := fsys.Stat(in.Path)
	if err != nil {
		return EditOutput{}, err
	}
	if info.IsDir() {
		return EditOutput{}, fmt.Errorf("%w: %q", ErrIsDirectory, in.Path)
	}
	if !info.Mode().IsRegular() {
		return EditOutput{}, fmt.Errorf("%w: %q", ErrNotRegularFile, in.Path)
	}
	if info.Size() > MaxFileBytes {
		return EditOutput{}, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, in.Path, info.Size(), MaxFileBytes)
	}
	perm := normalizeFilePerm(info.Mode())

	data, err := fsys.ReadFile(in.Path)
	if err != nil {
		return EditOutput{}, err
	}
	if int64(len(data)) > MaxFileBytes {
		return EditOutput{}, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, in.Path, len(data), MaxFileBytes)
	}
	if isBinaryData(data) {
		return EditOutput{}, fmt.Errorf("%w: %q", ErrBinaryFile, in.Path)
	}

	content := string(data)
	count := strings.Count(content, in.OldText)
	if count == 0 {
		return EditOutput{}, fmt.Errorf("%w: %q", ErrEditTargetNotFound, in.Path)
	}
	if !in.ReplaceAll && count > 1 {
		return EditOutput{}, fmt.Errorf(
			"%w: found %d occurrences in %q (set replace_all=true or provide more context)",
			ErrEditMultipleMatches,
			count,
			in.Path,
		)
	}

	replacements := 1
	if in.ReplaceAll {
		replacements = count
	}
	delta := int64(len(in.NewText)) - int64(len(in.OldText))
	if delta > 0 {
		maxAllowedDelta := MaxFileBytes - int64(len(content))
		if int64(replacements) > maxAllowedDelta/delta {
			return EditOutput{}, fmt.Errorf("%w: edited output for %q would exceed %d bytes", ErrFileTooLarge, in.Path, MaxFileBytes)
		}
	}

	var updated string
	if in.ReplaceAll {
		updated = strings.ReplaceAll(content, in.OldText, in.NewText)
	} else {
		updated = strings.Replace(content, in.OldText, in.NewText, 1)
	}

	if err = fsys.WriteFileAtomic(in.Path, []byte(updated), perm); err != nil {
		return EditOutput{}, err
	}

	return EditOutput{
		Path:         in.Path,
		Replacements: replacements,
	}, nil
}
