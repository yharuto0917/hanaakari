package hanaakari

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// Option configures a session opened by hanaakari.
type Option func(*optionState) error

type optionState struct {
	provider     Provider
	model        string
	modelSet     bool
	workDir      string
	systemPrompt string
	preset       Preset
	tools        []Tool
	maxLLMCalls  int
	logger       *slog.Logger

	providers map[Provider]ProviderConfig

	topAPIKey       string
	hasTopAPIKey    bool
	topBaseURL      string
	hasTopBaseURL   bool
	topOpenAIAPI    OpenAIAPI
	hasTopOpenAIAPI bool
}

type sessionConfig struct {
	Provider     Provider
	Model        string
	Providers    map[Provider]ProviderConfig
	WorkDir      string
	SystemPrompt string
	Preset       Preset
	Tools        []Tool
	MaxLLMCalls  int
	Logger       *slog.Logger
}

// WithProvider selects the primary LLM [Provider] for the session.
func WithProvider(p Provider) Option {
	return func(s *optionState) error {
		if !isValidProvider(p) {
			return fmt.Errorf("%w: unsupported provider %q", ErrInvalidOption, p)
		}
		s.provider = p
		return nil
	}
}

// WithModel sets the primary model name for the session.
// When omitted or empty, [DefaultModelForProvider] is used for the resolved provider.
func WithModel(model string) Option {
	return func(s *optionState) error {
		if model != "" && (strings.TrimSpace(model) == "" || strings.TrimSpace(model) != model || strings.ContainsAny(model, "\r\n")) {
			return fmt.Errorf("%w: model must not contain leading/trailing whitespace or newlines", ErrInvalidOption)
		}
		s.model = model
		s.modelSet = model != ""
		return nil
	}
}

// WithAPIKey sets the API key for the session's resolved primary [Provider].
// It overrides any APIKey registered via [WithProviderConfig] for that provider regardless of option order.
func WithAPIKey(apiKey string) Option {
	return func(s *optionState) error {
		s.topAPIKey = apiKey
		s.hasTopAPIKey = true
		return nil
	}
}

// WithBaseURL sets a custom HTTP/HTTPS base URL for the session's resolved primary [Provider].
// It overrides any BaseURL registered via [WithProviderConfig] for that provider regardless of option order.
func WithBaseURL(baseURL string) Option {
	return func(s *optionState) error {
		s.topBaseURL = baseURL
		s.hasTopBaseURL = true
		return nil
	}
}

// WithOpenAIAPI selects the OpenAI wire protocol for the session's resolved primary [Provider].
// Specifying it when the resolved primary provider is not [ProviderOpenAI] fails validation.
func WithOpenAIAPI(api OpenAIAPI) Option {
	return func(s *optionState) error {
		if !isValidOpenAIAPI(api) {
			return fmt.Errorf("%w: unsupported openai_api %q", ErrInvalidOption, api)
		}
		s.topOpenAIAPI = api
		s.hasTopOpenAIAPI = true
		return nil
	}
}

// WithProviderConfig registers an explicit [ProviderConfig] for provider p.
// Top-level [WithAPIKey], [WithBaseURL], and [WithOpenAIAPI] take precedence for the primary provider
// regardless of option order.
func WithProviderConfig(p Provider, cfg ProviderConfig) Option {
	return func(s *optionState) error {
		if !isValidProvider(p) {
			return fmt.Errorf("%w: unsupported provider %q", ErrInvalidOption, p)
		}
		s.providers[p] = cfg
		return nil
	}
}

// WithWorkDir sets the explicit working directory used by workspace tools.
// Required when using [PresetCoding] or [PresetReadOnly].
func WithWorkDir(dir string) Option {
	return func(s *optionState) error {
		s.workDir = dir
		return nil
	}
}

// WithSystemPrompt sets the base system instruction for the session.
func WithSystemPrompt(prompt string) Option {
	return func(s *optionState) error {
		s.systemPrompt = prompt
		return nil
	}
}

// WithPreset selects the built-in toolset [Preset] for the session.
func WithPreset(preset Preset) Option {
	return func(s *optionState) error {
		if !isValidPreset(preset) {
			return fmt.Errorf("%w: unsupported preset %q", ErrInvalidOption, preset)
		}
		s.preset = preset
		return nil
	}
}

// WithTools registers additional custom [Tool] instances for the session.
func WithTools(tools ...Tool) Option {
	copied := slices.Clone(tools)
	return func(s *optionState) error {
		for i, t := range copied {
			if t == nil {
				return fmt.Errorf("%w: tool at index %d is nil", ErrInvalidOption, i)
			}
			if err := validateTool(t); err != nil {
				return fmt.Errorf("tool at index %d: %w", i, err)
			}
		}
		s.tools = append(s.tools, copied...)
		return nil
	}
}

// WithMaxLLMCalls sets the maximum number of LLM calls permitted per run.
// A value of 0 resolves to [DefaultMaxLLMCalls]; -1 disables the limit; values below -1 are rejected.
func WithMaxLLMCalls(n int) Option {
	return func(s *optionState) error {
		if n < -1 {
			return fmt.Errorf("%w: max LLM calls must be >= -1, got %d", ErrInvalidOption, n)
		}
		s.maxLLMCalls = n
		return nil
	}
}

// WithLogger sets the structured logger used by the session.
// Passing nil selects a silent discard logger.
func WithLogger(logger *slog.Logger) Option {
	return func(s *optionState) error {
		s.logger = logger
		return nil
	}
}

func resolveConfig(opts ...Option) (sessionConfig, error) {
	state := optionState{
		provider:    DefaultProvider,
		preset:      PresetEmpty,
		maxLLMCalls: DefaultMaxLLMCalls,
		providers:   make(map[Provider]ProviderConfig),
	}

	for i, opt := range opts {
		if opt == nil {
			return sessionConfig{}, fmt.Errorf("%w: option at index %d is nil", ErrInvalidOption, i)
		}
		if err := opt(&state); err != nil {
			return sessionConfig{}, err
		}
	}

	if err := validateRegisteredTools(state.tools); err != nil {
		return sessionConfig{}, err
	}

	if presetRequiresWorkDir(state.preset) && strings.TrimSpace(state.workDir) == "" {
		return sessionConfig{}, fmt.Errorf("%w: preset %q requires WithWorkDir", ErrWorkDirRequired, state.preset)
	}

	maxLLMCalls := state.maxLLMCalls
	if maxLLMCalls == 0 {
		maxLLMCalls = DefaultMaxLLMCalls
	}

	merged := maps.Clone(state.providers)
	primaryCfg := merged[state.provider]
	if state.hasTopAPIKey {
		primaryCfg.APIKey = state.topAPIKey
	}
	if state.hasTopBaseURL {
		primaryCfg.BaseURL = state.topBaseURL
	}
	if state.hasTopOpenAIAPI {
		primaryCfg.OpenAIAPI = state.topOpenAIAPI
	}
	merged[state.provider] = primaryCfg

	validatedProviders := make(map[Provider]ProviderConfig, len(merged))
	for _, p := range supportedProviders {
		rawCfg, ok := merged[p]
		if !ok {
			continue
		}
		normalized, err := validateAndNormalizeProviderConfig(p, rawCfg)
		if err != nil {
			return sessionConfig{}, err
		}
		validatedProviders[p] = normalized
	}

	resolvedModel := state.model
	if !state.modelSet {
		resolvedModel = DefaultModelForProvider(state.provider)
	}

	logger := state.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return sessionConfig{
		Provider:     state.provider,
		Model:        resolvedModel,
		Providers:    validatedProviders,
		WorkDir:      state.workDir,
		SystemPrompt: state.systemPrompt,
		Preset:       state.preset,
		Tools:        slices.Clone(state.tools),
		MaxLLMCalls:  maxLLMCalls,
		Logger:       logger,
	}, nil
}
