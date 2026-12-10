package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

// MaxReadBytes is the maximum number of UTF-8 bytes returned by the read tool per call (256 KiB).
const MaxReadBytes = 256 * 1024

// Sentinel errors returned by the built-in read tool.
var (
	// ErrBinaryFile indicates that the target file contains binary or non-UTF-8 data.
	ErrBinaryFile = errors.New("tools: binary file is not supported")
	// ErrInvalidLineRange indicates that start_line or end_line is invalid or out of bounds.
	ErrInvalidLineRange = errors.New("tools: invalid line range")
)

// ReadInput defines the arguments for the built-in read tool.
type ReadInput struct {
	Path      string `json:"path" jsonschema:"Path to the file to read, relative to the workspace or an absolute path within the workspace."`
	StartLine int    `json:"start_line,omitempty" jsonschema:"Optional 1-based starting line number (inclusive). Defaults to 1."`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"Optional 1-based ending line number (inclusive). Defaults to the end of the file."`
}

// ReadOutput defines the structured result returned by the built-in read tool.
type ReadOutput struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	TotalLines int    `json:"total_lines"`
	Truncated  bool   `json:"truncated"`
}

// NewReadTool constructs the built-in read tool backed by fsys.
func NewReadTool(fsys FS) (Definition, error) {
	if fsys == nil {
		return Definition{}, fmt.Errorf("%w: filesystem must not be nil", ErrInvalidTool)
	}
	return NewCustom(
		"read",
		"Read UTF-8 text from a file within the workspace, with optional 1-based line range and 256 KiB output truncation.",
		RiskReadOnly,
		func(ctx context.Context, in ReadInput) (ReadOutput, error) {
			return executeRead(ctx, fsys, in)
		},
	)
}

func executeRead(ctx context.Context, fsys FS, in ReadInput) (ReadOutput, error) {
	if err := ctx.Err(); err != nil {
		return ReadOutput{}, err
	}
	if err := validateRawPath(in.Path); err != nil {
		return ReadOutput{}, err
	}
	if in.StartLine < 0 || in.EndLine < 0 {
		return ReadOutput{}, fmt.Errorf("%w: start_line (%d) and end_line (%d) must be non-negative", ErrInvalidLineRange, in.StartLine, in.EndLine)
	}
	if in.StartLine > 0 && in.EndLine > 0 && in.EndLine < in.StartLine {
		return ReadOutput{}, fmt.Errorf("%w: end_line (%d) must be >= start_line (%d)", ErrInvalidLineRange, in.EndLine, in.StartLine)
	}

	info, err := fsys.Stat(in.Path)
	if err != nil {
		return ReadOutput{}, err
	}
	if info.IsDir() {
		return ReadOutput{}, fmt.Errorf("%w: %q", ErrIsDirectory, in.Path)
	}
	if !info.Mode().IsRegular() {
		return ReadOutput{}, fmt.Errorf("%w: %q", ErrNotRegularFile, in.Path)
	}
	if info.Size() > MaxFileBytes {
		return ReadOutput{}, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, in.Path, info.Size(), MaxFileBytes)
	}

	data, err := fsys.ReadFile(in.Path)
	if err != nil {
		return ReadOutput{}, err
	}
	if int64(len(data)) > MaxFileBytes {
		return ReadOutput{}, fmt.Errorf("%w: %q (%d bytes > %d bytes)", ErrFileTooLarge, in.Path, len(data), MaxFileBytes)
	}
	if isBinaryData(data) {
		return ReadOutput{}, fmt.Errorf("%w: %q", ErrBinaryFile, in.Path)
	}

	if len(data) == 0 {
		if in.StartLine > 0 {
			return ReadOutput{}, fmt.Errorf("%w: start_line (%d) exceeds total lines (0)", ErrInvalidLineRange, in.StartLine)
		}
		return ReadOutput{
			Path:       in.Path,
			Content:    "",
			StartLine:  0,
			EndLine:    0,
			TotalLines: 0,
			Truncated:  false,
		}, nil
	}

	spans := computeLineSpans(data)
	totalLines := len(spans)

	startLine := in.StartLine
	if startLine == 0 {
		startLine = 1
	}
	if startLine > totalLines {
		return ReadOutput{}, fmt.Errorf("%w: start_line (%d) exceeds total lines (%d)", ErrInvalidLineRange, startLine, totalLines)
	}

	endLine := in.EndLine
	if endLine == 0 || endLine > totalLines {
		endLine = totalLines
	}

	selected := data[spans[startLine-1].start:spans[endLine-1].end]
	truncated := false
	returnedEndLine := endLine

	if len(selected) > MaxReadBytes {
		selected = truncateUTF8(selected, MaxReadBytes)
		truncated = true
		if len(selected) == 0 {
			returnedEndLine = startLine - 1
		} else {
			returnedEndLine = startLine + bytes.Count(selected[:len(selected)-1], []byte{'\n'})
		}
	}

	return ReadOutput{
		Path:       in.Path,
		Content:    string(selected),
		StartLine:  startLine,
		EndLine:    returnedEndLine,
		TotalLines: totalLines,
		Truncated:  truncated,
	}, nil
}

type lineSpan struct {
	start int
	end   int
}

func computeLineSpans(data []byte) []lineSpan {
	if len(data) == 0 {
		return nil
	}
	spans := make([]lineSpan, 0, bytes.Count(data, []byte{'\n'})+1)
	lineStart := 0
	for i, b := range data {
		if b == '\n' {
			spans = append(spans, lineSpan{start: lineStart, end: i + 1})
			lineStart = i + 1
		}
	}
	if lineStart < len(data) {
		spans = append(spans, lineSpan{start: lineStart, end: len(data)})
	}
	return spans
}

func isBinaryData(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}

func truncateUTF8(b []byte, maxBytes int) []byte {
	if len(b) <= maxBytes {
		return b
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return b[:cut]
}
