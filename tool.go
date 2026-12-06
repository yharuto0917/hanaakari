package hanaakari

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
