package hanaakari

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Default provider and per-provider default model identifiers.
const (
	// DefaultProvider is the default LLM provider when [WithProvider] is omitted.
	DefaultProvider = ProviderGemini
	// DefaultGeminiModel is the default model name for [ProviderGemini].
	DefaultGeminiModel = "gemini-4-hydrogen"
	// DefaultAnthropicModel is the default model name for [ProviderAnthropic].
	DefaultAnthropicModel = "claude-sonnet-5-5"
	// DefaultOpenAIModel is the default model name for [ProviderOpenAI].
	DefaultOpenAIModel = "gpt-6.2-sol"
)

// Provider identifies a supported LLM provider backend.
type Provider string

// Supported LLM providers.
const (
	// ProviderGemini selects the Google Gemini API backend.
	ProviderGemini Provider = "gemini"
	// ProviderAnthropic selects the Anthropic Messages API backend.
	ProviderAnthropic Provider = "anthropic"
	// ProviderOpenAI selects the OpenAI API backend.
	ProviderOpenAI Provider = "openai"
)

// OpenAIAPI selects the OpenAI HTTP protocol used with [ProviderOpenAI].
type OpenAIAPI string

// Supported OpenAI API protocols.
const (
	// OpenAIAPIResponses selects the OpenAI Responses API.
	OpenAIAPIResponses OpenAIAPI = "responses"
	// OpenAIAPIChatCompletions selects the OpenAI Chat Completions API.
	OpenAIAPIChatCompletions OpenAIAPI = "chat_completions"
)

// ProviderConfig holds explicit authentication and endpoint settings for a single [Provider].
type ProviderConfig struct {
	APIKey    string    `json:"-"`
	BaseURL   string    `json:"base_url,omitempty"`
	OpenAIAPI OpenAIAPI `json:"openai_api,omitempty"`
}

// DefaultModelForProvider returns the default model name for p,
// or an empty string if p is not a recognized [Provider].
func DefaultModelForProvider(p Provider) string {
	switch p {
	case ProviderGemini:
		return DefaultGeminiModel
	case ProviderAnthropic:
		return DefaultAnthropicModel
	case ProviderOpenAI:
		return DefaultOpenAIModel
	default:
		return ""
	}
}

var supportedProviders = []Provider{
	ProviderGemini,
	ProviderAnthropic,
	ProviderOpenAI,
}

func isValidProvider(p Provider) bool {
	return slices.Contains(supportedProviders, p)
}

func isValidOpenAIAPI(api OpenAIAPI) bool {
	switch api {
	case OpenAIAPIResponses, OpenAIAPIChatCompletions:
		return true
	default:
		return false
	}
}

func validateBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	if strings.TrimSpace(raw) != raw {
		return fmt.Errorf("%w: base URL %q must not have leading or trailing whitespace", ErrInvalidOption, raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid base URL %q: %w", ErrInvalidOption, raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%w: base URL %q must use http or https scheme", ErrInvalidOption, raw)
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: base URL %q must include a host", ErrInvalidOption, raw)
	}
	return nil
}

func validateAndNormalizeProviderConfig(p Provider, cfg ProviderConfig) (ProviderConfig, error) {
	if !isValidProvider(p) {
		return ProviderConfig{}, fmt.Errorf("%w: unsupported provider %q", ErrInvalidOption, p)
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return ProviderConfig{}, fmt.Errorf("%w: provider %q requires a non-empty API key", ErrInvalidOption, p)
	}
	if strings.TrimSpace(cfg.APIKey) != cfg.APIKey || strings.ContainsAny(cfg.APIKey, "\r\n") {
		return ProviderConfig{}, fmt.Errorf("%w: provider %q API key must not contain leading/trailing whitespace or newlines", ErrInvalidOption, p)
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return ProviderConfig{}, fmt.Errorf("provider %q: %w", p, err)
	}
	if p != ProviderOpenAI {
		if cfg.OpenAIAPI != "" {
			return ProviderConfig{}, fmt.Errorf("%w: openai_api cannot be set for provider %q", ErrInvalidOption, p)
		}
		return cfg, nil
	}
	if cfg.OpenAIAPI == "" {
		cfg.OpenAIAPI = OpenAIAPIResponses
		return cfg, nil
	}
	if !isValidOpenAIAPI(cfg.OpenAIAPI) {
		return ProviderConfig{}, fmt.Errorf("%w: unsupported openai_api %q", ErrInvalidOption, cfg.OpenAIAPI)
	}
	return cfg, nil
}
