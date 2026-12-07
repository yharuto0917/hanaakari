package hanaakari

import (
	"encoding/json"
	"time"
)

// EventKind classifies a streaming [Event] emitted during a session run.
type EventKind string

// Supported streaming event kinds.
const (
	// EventTextDelta carries an incremental assistant text fragment.
	EventTextDelta EventKind = "text_delta"
	// EventThoughtDelta carries an incremental assistant reasoning fragment.
	EventThoughtDelta EventKind = "thought_delta"
	// EventToolStart reports that a tool invocation has started.
	EventToolStart EventKind = "tool_start"
	// EventToolResult reports the completion or failure of a tool invocation.
	EventToolResult EventKind = "tool_result"
	// EventTurnStart marks the beginning of an agent turn.
	EventTurnStart EventKind = "turn_start"
	// EventTurnEnd marks the completion of an agent turn.
	EventTurnEnd EventKind = "turn_end"
)

// TokenUsage records token counts reported by a model for a turn or event.
type TokenUsage struct {
	InputTokens   int64 `json:"input_tokens,omitempty"`
	OutputTokens  int64 `json:"output_tokens,omitempty"`
	ThoughtTokens int64 `json:"thought_tokens,omitempty"`
}

// Event is a provider-agnostic streaming event emitted during a session run.
type Event struct {
	Kind       EventKind       `json:"kind"`
	Timestamp  time.Time       `json:"timestamp"`
	SessionID  string          `json:"session_id,omitempty"`
	EntryID    string          `json:"entry_id,omitempty"`
	Turn       int             `json:"turn,omitempty"`
	Text       string          `json:"text,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	ToolArgs   json.RawMessage `json:"tool_args,omitempty"`
	ToolOutput json.RawMessage `json:"tool_output,omitempty"`
	ToolError  string          `json:"tool_error,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
	Usage      *TokenUsage     `json:"usage,omitempty"`
}
