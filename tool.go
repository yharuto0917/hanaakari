package hanaakari

import (
	"context"
	"fmt"

	"github.com/yharuto0917/hanaakari/internal/tools"
)

// ToolRiskLevel classifies the side-effect risk of a [Tool].
type ToolRiskLevel string

// Supported tool risk levels.
const (
	// RiskReadOnly indicates a tool that only reads data without side effects.
	RiskReadOnly ToolRiskLevel = "read_only"
	// RiskWrite indicates a tool that creates or modifies files or local state.
	RiskWrite ToolRiskLevel = "write"
	// RiskExec indicates a tool that executes external commands or processes.
	RiskExec ToolRiskLevel = "exec"
	// RiskExternal indicates a user-defined or external tool with arbitrary side effects.
	RiskExternal ToolRiskLevel = "external"
)

// Tool represents a callable tool registered with a session.
type Tool interface {
	Name() string
	Description() string
	Risk() ToolRiskLevel
	hanaakariTool()
}

type toolOptions struct {
	risk ToolRiskLevel
	err  error
}

// ToolOption configures a [Tool] created by [NewTool].
type ToolOption func(*toolOptions)

// WithToolRisk overrides the side-effect [ToolRiskLevel] of a custom [Tool].
// Tools created by [NewTool] default to [RiskExternal].
func WithToolRisk(risk ToolRiskLevel) ToolOption {
	return func(o *toolOptions) {
		if !isValidToolRisk(risk) {
			if o.err == nil {
				o.err = fmt.Errorf("%w: unsupported tool risk level %q", ErrInvalidOption, risk)
			}
			return
		}
		o.risk = risk
	}
}

// NewTool constructs a type-safe custom [Tool] backed by fn.
//
// In must be a struct, map, or pointer to one so the tool schema is portable
// across all supported LLM providers. By default the tool has risk level
// [RiskExternal], which can be overridden via [WithToolRisk]. Validation errors
// are recorded on the returned [Tool] and rejected with [ErrInvalidOption] when
// configuring a session.
func NewTool[In any, Out any](
	name, description string,
	fn func(context.Context, In) (Out, error),
	opts ...ToolOption,
) Tool {
	o := toolOptions{
		risk: RiskExternal,
	}
	for i, opt := range opts {
		if opt == nil {
			if o.err == nil {
				o.err = fmt.Errorf("%w: tool option at index %d is nil", ErrInvalidOption, i)
			}
			continue
		}
		opt(&o)
	}

	ct := &customTool{
		name:        name,
		description: description,
		risk:        o.risk,
	}
	if o.err != nil {
		ct.err = o.err
		return ct
	}

	def, err := tools.NewCustom(name, description, tools.RiskLevel(o.risk), fn)
	if err != nil {
		ct.err = fmt.Errorf("%w: %w", ErrInvalidOption, err)
		return ct
	}
	ct.def = def
	return ct
}

type customTool struct {
	name        string
	description string
	risk        ToolRiskLevel
	def         tools.Definition
	err         error
}

// Name returns the tool's unique name.
func (t *customTool) Name() string { return t.name }

// Description returns the tool's human-readable description.
func (t *customTool) Description() string { return t.description }

// Risk returns the tool's side-effect risk level.
func (t *customTool) Risk() ToolRiskLevel { return t.risk }

func (t *customTool) hanaakariTool() {}

func (t *customTool) definition() (tools.Definition, error) {
	if t.err != nil {
		return tools.Definition{}, t.err
	}
	return t.def, nil
}

type toolDefinitionProvider interface {
	definition() (tools.Definition, error)
}

func isValidToolRisk(risk ToolRiskLevel) bool {
	return tools.IsValidRisk(tools.RiskLevel(risk))
}

func validateTool(t Tool) error {
	if t == nil {
		return fmt.Errorf("%w: tool must not be nil", ErrInvalidOption)
	}
	if provider, ok := t.(toolDefinitionProvider); ok {
		if _, err := provider.definition(); err != nil {
			return err
		}
	}
	return nil
}

func validateRegisteredTools(registered []Tool) error {
	seen := make(map[string]struct{}, len(registered))
	for i, t := range registered {
		if t == nil {
			return fmt.Errorf("%w: tool at index %d is nil", ErrInvalidOption, i)
		}
		name := t.Name()
		if _, exists := seen[name]; exists {
			return fmt.Errorf("%w: %w: tool %q is registered more than once", ErrInvalidOption, tools.ErrDuplicateTool, name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func extractToolDefinition(t Tool) (tools.Definition, error) {
	if t == nil {
		return tools.Definition{}, fmt.Errorf("%w: tool must not be nil", ErrInvalidOption)
	}
	provider, ok := t.(toolDefinitionProvider)
	if !ok {
		return tools.Definition{}, fmt.Errorf("%w: unsupported tool implementation %T", ErrInvalidOption, t)
	}
	return provider.definition()
}
