package hanaakari

// Core harness constants.
const (
	// Name is the canonical harness identifier.
	Name = "hanaakari"
	// DefaultMaxLLMCalls is the default upper bound on LLM calls per run when not explicitly specified.
	DefaultMaxLLMCalls = 200
)

// PromptInput represents a user prompt and optional inline attachments passed to a session run.
type PromptInput struct {
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Attachment represents an inline binary payload attached to a [PromptInput].
type Attachment struct {
	MIMEType string `json:"mime_type"`
	Data     []byte `json:"data"`
}
