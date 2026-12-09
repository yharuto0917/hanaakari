// Package tools provides internal ADK tool definitions, generic custom tool bridges,
// and a registry for duplicate detection and risk lookups.
package tools

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// RiskLevel classifies the side-effect risk of a registered tool.
type RiskLevel string

// Supported tool risk levels matching the root package constants.
const (
	// RiskReadOnly indicates a tool that only reads data without side effects.
	RiskReadOnly RiskLevel = "read_only"
	// RiskWrite indicates a tool that creates or modifies files or local state.
	RiskWrite RiskLevel = "write"
	// RiskExec indicates a tool that executes external commands or processes.
	RiskExec RiskLevel = "exec"
	// RiskExternal indicates a user-defined or external tool with arbitrary side effects.
	RiskExternal RiskLevel = "external"
)

// Sentinel errors returned by tool construction and registry operations.
var (
	// ErrInvalidTool indicates that a tool definition failed validation.
	ErrInvalidTool = errors.New("tools: invalid tool")
	// ErrDuplicateTool indicates that a tool with the same name is already registered.
	ErrDuplicateTool = errors.New("tools: duplicate tool")
)

// Definition pairs a validated ADK tool with its metadata and side-effect [RiskLevel].
type Definition struct {
	Name        string
	Description string
	Risk        RiskLevel
	ADKTool     adktool.Tool
}

// IsValidRisk reports whether risk is one of the recognized [RiskLevel] values.
func IsValidRisk(risk RiskLevel) bool {
	switch risk {
	case RiskReadOnly, RiskWrite, RiskExec, RiskExternal:
		return true
	default:
		return false
	}
}

// NewCustom validates the tool metadata, input type constraint (struct or map after
// pointer dereferencing), and handler function, then wraps fn as an ADK function tool
// while delegating [agent.Context] to [context.Context].
func NewCustom[In any, Out any](
	name, description string,
	risk RiskLevel,
	fn func(context.Context, In) (Out, error),
) (Definition, error) {
	if err := validateName(name); err != nil {
		return Definition{}, err
	}
	if err := validateDescription(name, description); err != nil {
		return Definition{}, err
	}
	if !IsValidRisk(risk) {
		return Definition{}, fmt.Errorf("%w: unsupported risk level %q", ErrInvalidTool, risk)
	}
	if fn == nil {
		return Definition{}, fmt.Errorf("%w: tool %q handler function must not be nil", ErrInvalidTool, name)
	}
	if err := validateInputType[In](); err != nil {
		return Definition{}, fmt.Errorf("tool %q: %w", name, err)
	}

	adkTool, err := functiontool.New(
		functiontool.Config{
			Name:        name,
			Description: description,
		},
		func(ctx agent.Context, input In) (Out, error) {
			return fn(ctx, input)
		},
	)
	if err != nil {
		return Definition{}, fmt.Errorf("%w: build ADK function tool %q: %w", ErrInvalidTool, name, err)
	}

	return Definition{
		Name:        name,
		Description: description,
		Risk:        risk,
		ADKTool:     adkTool,
	}, nil
}

func validateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: tool name must not be empty", ErrInvalidTool)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: tool name %q must be valid UTF-8", ErrInvalidTool, name)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: tool name %q must not contain control characters", ErrInvalidTool, name)
		}
		if unicode.IsSpace(r) {
			return fmt.Errorf("%w: tool name %q must not contain whitespace", ErrInvalidTool, name)
		}
	}
	return nil
}

func validateDescription(name, description string) error {
	if !utf8.ValidString(description) {
		return fmt.Errorf("%w: tool %q description must be valid UTF-8", ErrInvalidTool, name)
	}
	if strings.TrimSpace(description) == "" {
		return fmt.Errorf("%w: tool %q description must not be empty", ErrInvalidTool, name)
	}
	for _, r := range description {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return fmt.Errorf("%w: tool %q description must not contain control characters", ErrInvalidTool, name)
		}
	}
	return nil
}

func validateInputType[In any]() error {
	rawType := reflect.TypeFor[In]()
	resolved := rawType
	for resolved != nil && resolved.Kind() == reflect.Pointer {
		resolved = resolved.Elem()
	}
	if resolved == nil || (resolved.Kind() != reflect.Struct && resolved.Kind() != reflect.Map) {
		return fmt.Errorf("%w: input type must be a struct or map (or pointer to one), got %v", ErrInvalidTool, rawType)
	}
	return nil
}
