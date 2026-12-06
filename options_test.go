package hanaakari

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"
)

type stubTool struct {
	name        string
	description string
	risk        ToolRiskLevel
}

func (s stubTool) Name() string        { return s.name }
func (s stubTool) Description() string { return s.description }
func (s stubTool) Risk() ToolRiskLevel { return s.risk }
func (s stubTool) hanaakariTool()      {}

// Non-parallel because t.Setenv mutates process environment variables.
func TestResolveConfigIgnoresAmbientEnv(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "env-gemini-key")
	t.Setenv("GOOGLE_API_KEY", "env-google-key")
	t.Setenv("ANTHROPIC_API_KEY", "env-anthropic-key")
	t.Setenv("OPENAI_API_KEY", "env-openai-key")
	t.Setenv("ADK_MAX_LLM_CALLS", "999")

	for _, provider := range []Provider{ProviderGemini, ProviderAnthropic, ProviderOpenAI} {
		_, err := resolveConfig(WithProvider(provider))
		if !errors.Is(err, ErrInvalidOption) {
			t.Fatalf("provider %q without WithAPIKey: got err=%v, want ErrInvalidOption", provider, err)
		}
	}

	cfg, err := resolveConfig(
		WithAPIKey("explicit-key"),
		WithMaxLLMCalls(0),
	)
	if err != nil {
		t.Fatalf("resolveConfig failed: %v", err)
	}
	if cfg.MaxLLMCalls != DefaultMaxLLMCalls {
		t.Fatalf("MaxLLMCalls = %d, want %d", cfg.MaxLLMCalls, DefaultMaxLLMCalls)
	}
}

func TestResolveConfigDefaultsAndProviderModels(t *testing.T) {
	t.Parallel()

	t.Run("default provider is gemini with default model", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(WithAPIKey("gem-key"))
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if cfg.Provider != DefaultProvider {
			t.Errorf("Provider = %q, want %q", cfg.Provider, DefaultProvider)
		}
		if cfg.Model != DefaultGeminiModel {
			t.Errorf("Model = %q, want %q", cfg.Model, DefaultGeminiModel)
		}
		if cfg.Preset != PresetEmpty {
			t.Errorf("Preset = %q, want %q", cfg.Preset, PresetEmpty)
		}
		if cfg.MaxLLMCalls != DefaultMaxLLMCalls {
			t.Errorf("MaxLLMCalls = %d, want %d", cfg.MaxLLMCalls, DefaultMaxLLMCalls)
		}
		if cfg.Logger == nil {
			t.Fatal("Logger = nil, want non-nil discard logger")
		}
		if got := cfg.Providers[ProviderGemini]; got.APIKey != "gem-key" || got.BaseURL != "" || got.OpenAIAPI != "" {
			t.Errorf("Providers[gemini] = %+v, want APIKey=gem-key only", got)
		}
	})

	t.Run("anthropic without WithModel resolves anthropic default model", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(
			WithProvider(ProviderAnthropic),
			WithAPIKey("ant-key"),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if cfg.Provider != ProviderAnthropic {
			t.Errorf("Provider = %q, want %q", cfg.Provider, ProviderAnthropic)
		}
		if cfg.Model != DefaultAnthropicModel {
			t.Errorf("Model = %q, want %q", cfg.Model, DefaultAnthropicModel)
		}
	})

	t.Run("openai without WithModel resolves openai default model and responses api", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(
			WithProvider(ProviderOpenAI),
			WithAPIKey("oai-key"),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if cfg.Provider != ProviderOpenAI {
			t.Errorf("Provider = %q, want %q", cfg.Provider, ProviderOpenAI)
		}
		if cfg.Model != DefaultOpenAIModel {
			t.Errorf("Model = %q, want %q", cfg.Model, DefaultOpenAIModel)
		}
		if got := cfg.Providers[ProviderOpenAI].OpenAIAPI; got != OpenAIAPIResponses {
			t.Errorf("OpenAIAPI = %q, want %q", got, OpenAIAPIResponses)
		}
	})

	t.Run("explicit model and empty model reset", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(
			WithProvider(ProviderOpenAI),
			WithAPIKey("oai-key"),
			WithModel("gpt-5-mini"),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if cfg.Model != "gpt-5-mini" {
			t.Errorf("Model = %q, want %q", cfg.Model, "gpt-5-mini")
		}

		resetCfg, err := resolveConfig(
			WithProvider(ProviderAnthropic),
			WithAPIKey("ant-key"),
			WithModel("custom"),
			WithModel(""),
		)
		if err != nil {
			t.Fatalf("resolveConfig with reset model failed: %v", err)
		}
		if resetCfg.Model != DefaultAnthropicModel {
			t.Errorf("Model = %q, want %q", resetCfg.Model, DefaultAnthropicModel)
		}
	})
}

func TestResolveConfigProviderMergeOrderIndependent(t *testing.T) {
	t.Parallel()

	orders := [][]Option{
		{
			WithProvider(ProviderOpenAI),
			WithProviderConfig(ProviderOpenAI, ProviderConfig{
				APIKey:    "from-provider-config",
				BaseURL:   "https://cfg.example.com/v1",
				OpenAIAPI: OpenAIAPIResponses,
			}),
			WithAPIKey("from-top-level"),
			WithBaseURL("https://top.example.com/v1"),
			WithOpenAIAPI(OpenAIAPIChatCompletions),
		},
		{
			WithAPIKey("from-top-level"),
			WithBaseURL("https://top.example.com/v1"),
			WithOpenAIAPI(OpenAIAPIChatCompletions),
			WithProviderConfig(ProviderOpenAI, ProviderConfig{
				APIKey:    "from-provider-config",
				BaseURL:   "https://cfg.example.com/v1",
				OpenAIAPI: OpenAIAPIResponses,
			}),
			WithProvider(ProviderOpenAI),
		},
	}

	for idx, opts := range orders {
		cfg, err := resolveConfig(opts...)
		if err != nil {
			t.Fatalf("order[%d]: resolveConfig failed: %v", idx, err)
		}
		if cfg.Provider != ProviderOpenAI {
			t.Fatalf("order[%d]: Provider = %q, want %q", idx, cfg.Provider, ProviderOpenAI)
		}
		got := cfg.Providers[ProviderOpenAI]
		if got.APIKey != "from-top-level" {
			t.Errorf("order[%d]: APIKey = %q, want %q", idx, got.APIKey, "from-top-level")
		}
		if got.BaseURL != "https://top.example.com/v1" {
			t.Errorf("order[%d]: BaseURL = %q, want %q", idx, got.BaseURL, "https://top.example.com/v1")
		}
		if got.OpenAIAPI != OpenAIAPIChatCompletions {
			t.Errorf("order[%d]: OpenAIAPI = %q, want %q", idx, got.OpenAIAPI, OpenAIAPIChatCompletions)
		}
		if len(cfg.Providers) != 1 {
			t.Errorf("order[%d]: len(Providers) = %d, want 1", idx, len(cfg.Providers))
		}
	}

	t.Run("partial top-level override preserves ProviderConfig fields", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(
			WithAPIKey("from-top-level"),
			WithProviderConfig(ProviderOpenAI, ProviderConfig{
				APIKey:  "from-provider-config",
				BaseURL: "https://cfg.example.com/v1",
			}),
			WithProvider(ProviderOpenAI),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		got := cfg.Providers[ProviderOpenAI]
		if got.APIKey != "from-top-level" {
			t.Errorf("APIKey = %q, want %q", got.APIKey, "from-top-level")
		}
		if got.BaseURL != "https://cfg.example.com/v1" {
			t.Errorf("BaseURL = %q, want %q", got.BaseURL, "https://cfg.example.com/v1")
		}
		if got.OpenAIAPI != OpenAIAPIResponses {
			t.Errorf("OpenAIAPI = %q, want %q", got.OpenAIAPI, OpenAIAPIResponses)
		}
	})

	t.Run("empty top-level WithBaseURL clears ProviderConfig BaseURL", func(t *testing.T) {
		t.Parallel()

		cfg, err := resolveConfig(
			WithProvider(ProviderOpenAI),
			WithProviderConfig(ProviderOpenAI, ProviderConfig{
				APIKey:  "oai-key",
				BaseURL: "https://cfg.example.com/v1",
			}),
			WithBaseURL(""),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if got := cfg.Providers[ProviderOpenAI].BaseURL; got != "" {
			t.Errorf("BaseURL = %q, want empty", got)
		}
	})
}

func TestResolveConfigMultiProviderAndTopLevelOverrides(t *testing.T) {
	t.Parallel()

	cfg, err := resolveConfig(
		WithProvider(ProviderGemini),
		WithProviderConfig(ProviderGemini, ProviderConfig{
			APIKey:  "gem-key",
			BaseURL: "https://old.example.com",
		}),
		WithProviderConfig(ProviderAnthropic, ProviderConfig{
			APIKey:  "ant-key",
			BaseURL: "https://anthropic.example.com",
		}),
		WithBaseURL("http://127.0.0.1:8080"),
		WithSystemPrompt("You are helpful."),
		WithPreset(PresetCoding),
		WithWorkDir("/tmp/workspace"),
		WithMaxLLMCalls(-1),
	)
	if err != nil {
		t.Fatalf("resolveConfig failed: %v", err)
	}

	if cfg.Providers[ProviderGemini].BaseURL != "http://127.0.0.1:8080" {
		t.Errorf("gemini BaseURL = %q, want override", cfg.Providers[ProviderGemini].BaseURL)
	}
	if cfg.Providers[ProviderAnthropic].APIKey != "ant-key" {
		t.Errorf("anthropic APIKey = %q, want ant-key", cfg.Providers[ProviderAnthropic].APIKey)
	}
	if cfg.SystemPrompt != "You are helpful." {
		t.Errorf("SystemPrompt = %q, want %q", cfg.SystemPrompt, "You are helpful.")
	}
	if cfg.Preset != PresetCoding {
		t.Errorf("Preset = %q, want %q", cfg.Preset, PresetCoding)
	}
	if cfg.WorkDir != "/tmp/workspace" {
		t.Errorf("WorkDir = %q, want %q", cfg.WorkDir, "/tmp/workspace")
	}
	if cfg.MaxLLMCalls != -1 {
		t.Errorf("MaxLLMCalls = %d, want -1", cfg.MaxLLMCalls)
	}

	t.Run("PresetReadOnly with WorkDir and positive MaxLLMCalls", func(t *testing.T) {
		t.Parallel()

		roCfg, err := resolveConfig(
			WithAPIKey("gem-key"),
			WithPreset(PresetReadOnly),
			WithWorkDir("/tmp/ro-workspace"),
			WithMaxLLMCalls(10),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if roCfg.Preset != PresetReadOnly {
			t.Errorf("Preset = %q, want %q", roCfg.Preset, PresetReadOnly)
		}
		if roCfg.WorkDir != "/tmp/ro-workspace" {
			t.Errorf("WorkDir = %q, want %q", roCfg.WorkDir, "/tmp/ro-workspace")
		}
		if roCfg.MaxLLMCalls != 10 {
			t.Errorf("MaxLLMCalls = %d, want 10", roCfg.MaxLLMCalls)
		}
	})

	t.Run("explicit PresetEmpty and MaxLLMCalls reset to 0", func(t *testing.T) {
		t.Parallel()

		emptyCfg, err := resolveConfig(
			WithAPIKey("gem-key"),
			WithPreset(PresetEmpty),
			WithMaxLLMCalls(10),
			WithMaxLLMCalls(0),
			WithTools(),
		)
		if err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}
		if emptyCfg.Preset != PresetEmpty {
			t.Errorf("Preset = %q, want %q", emptyCfg.Preset, PresetEmpty)
		}
		if emptyCfg.MaxLLMCalls != DefaultMaxLLMCalls {
			t.Errorf("MaxLLMCalls = %d, want %d", emptyCfg.MaxLLMCalls, DefaultMaxLLMCalls)
		}
		if len(emptyCfg.Tools) != 0 {
			t.Errorf("len(Tools) = %d, want 0", len(emptyCfg.Tools))
		}
	})
}

func TestResolveConfigValidationFailures(t *testing.T) {
	t.Parallel()

	validTool := stubTool{name: "echo", description: "echo tool", risk: RiskExternal}

	tests := []struct {
		name    string
		opts    []Option
		wantErr error
	}{
		{
			name:    "unknown provider",
			opts:    []Option{WithProvider(Provider("azure")), WithAPIKey("k")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "empty provider",
			opts:    []Option{WithProvider(Provider("")), WithAPIKey("k")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "unknown provider in WithProviderConfig",
			opts:    []Option{WithAPIKey("k"), WithProviderConfig(Provider("unknown"), ProviderConfig{APIKey: "k2"})},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "openai api specified for gemini via top-level option",
			opts:    []Option{WithProvider(ProviderGemini), WithAPIKey("k"), WithOpenAIAPI(OpenAIAPIResponses)},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "openai api specified for anthropic via top-level option",
			opts:    []Option{WithProvider(ProviderAnthropic), WithAPIKey("k"), WithOpenAIAPI(OpenAIAPIChatCompletions)},
			wantErr: ErrInvalidOption,
		},
		{
			name: "openai api specified for anthropic via ProviderConfig",
			opts: []Option{
				WithProvider(ProviderAnthropic),
				WithProviderConfig(ProviderAnthropic, ProviderConfig{
					APIKey:    "k",
					OpenAIAPI: OpenAIAPIResponses,
				}),
			},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "unsupported openai api via top-level option",
			opts:    []Option{WithProvider(ProviderOpenAI), WithAPIKey("k"), WithOpenAIAPI(OpenAIAPI("legacy"))},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "empty openai api via top-level option",
			opts:    []Option{WithProvider(ProviderOpenAI), WithAPIKey("k"), WithOpenAIAPI(OpenAIAPI(""))},
			wantErr: ErrInvalidOption,
		},
		{
			name: "unsupported openai api via ProviderConfig",
			opts: []Option{
				WithProvider(ProviderOpenAI),
				WithProviderConfig(ProviderOpenAI, ProviderConfig{
					APIKey:    "k",
					OpenAIAPI: OpenAIAPI("legacy"),
				}),
			},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "file scheme base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("file:///etc/passwd")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "ftp scheme base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("ftp://example.com")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "empty host base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("https://")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "path-only empty host base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("http:///v1")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "port-only empty hostname base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("http://:8080")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "whitespace padded base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL(" https://api.example.com")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "malformed base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("://bad")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "unclosed IPv6 host base URL rejected",
			opts:    []Option{WithAPIKey("k"), WithBaseURL("https://[::1")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "APIKey with trailing newline rejected",
			opts:    []Option{WithAPIKey("sk-secret\n")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "APIKey with surrounding spaces rejected",
			opts:    []Option{WithAPIKey(" sk-secret ")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "model with surrounding spaces rejected",
			opts:    []Option{WithAPIKey("k"), WithModel(" gpt-5 ")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "model with newline rejected",
			opts:    []Option{WithAPIKey("k"), WithModel("gpt-5\n")},
			wantErr: ErrInvalidOption,
		},
		{
			name: "invalid base URL on secondary provider rejected",
			opts: []Option{
				WithAPIKey("k"),
				WithProviderConfig(ProviderOpenAI, ProviderConfig{
					APIKey:  "oai-key",
					BaseURL: "ftp://invalid.example.com",
				}),
			},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "empty top-level APIKey overrides ProviderConfig and fails",
			opts:    []Option{WithProviderConfig(ProviderGemini, ProviderConfig{APIKey: "k"}), WithAPIKey("")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "whitespace-only APIKey rejected",
			opts:    []Option{WithAPIKey("   ")},
			wantErr: ErrInvalidOption,
		},
		{
			name: "secondary registered provider missing APIKey rejected",
			opts: []Option{
				WithAPIKey("gem-key"),
				WithProviderConfig(ProviderAnthropic, ProviderConfig{BaseURL: "https://api.anthropic.com"}),
			},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "PresetCoding without WorkDir fails with ErrWorkDirRequired",
			opts:    []Option{WithAPIKey("k"), WithPreset(PresetCoding)},
			wantErr: ErrWorkDirRequired,
		},
		{
			name:    "PresetCoding with whitespace WorkDir fails with ErrWorkDirRequired",
			opts:    []Option{WithAPIKey("k"), WithPreset(PresetCoding), WithWorkDir("   ")},
			wantErr: ErrWorkDirRequired,
		},
		{
			name:    "PresetReadOnly without WorkDir fails with ErrWorkDirRequired",
			opts:    []Option{WithAPIKey("k"), WithPreset(PresetReadOnly)},
			wantErr: ErrWorkDirRequired,
		},
		{
			name:    "undefined preset rejected",
			opts:    []Option{WithAPIKey("k"), WithPreset(Preset("custom"))},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "empty preset rejected",
			opts:    []Option{WithAPIKey("k"), WithPreset(Preset(""))},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "MaxLLMCalls below -1 rejected",
			opts:    []Option{WithAPIKey("k"), WithMaxLLMCalls(-2)},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "whitespace-only model rejected",
			opts:    []Option{WithAPIKey("k"), WithModel("   ")},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "nil option rejected",
			opts:    []Option{WithAPIKey("k"), nil},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "nil tool rejected",
			opts:    []Option{WithAPIKey("k"), WithTools(nil)},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "nil tool mixed with valid tool rejected",
			opts:    []Option{WithAPIKey("k"), WithTools(validTool, nil)},
			wantErr: ErrInvalidOption,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := resolveConfig(tc.opts...)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("resolveConfig() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestResolveConfigToolsAccumulationAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	t1 := stubTool{name: "t1", description: "first", risk: RiskReadOnly}
	t2 := stubTool{name: "t2", description: "second", risk: RiskWrite}
	input := []Tool{t1}

	opt := WithTools(input...)
	input[0] = nil

	cfg, err := resolveConfig(
		WithAPIKey("k"),
		opt,
		WithTools(t2),
	)
	if err != nil {
		t.Fatalf("resolveConfig failed: %v", err)
	}
	if len(cfg.Tools) != 2 {
		t.Fatalf("len(Tools) = %d, want 2", len(cfg.Tools))
	}
	if cfg.Tools[0].Name() != "t1" || cfg.Tools[1].Name() != "t2" {
		t.Fatalf("Tools = [%q, %q], want [t1, t2]", cfg.Tools[0].Name(), cfg.Tools[1].Name())
	}
}

// Non-parallel because slog.SetDefault mutates the process-global default logger.
func TestResolveConfigLoggerSilentByDefaultAndOnNil(t *testing.T) {
	var defaultBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&defaultBuf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
	})

	var overriddenBuf bytes.Buffer
	overriddenLogger := slog.New(slog.NewTextHandler(&overriddenBuf, nil))

	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{name: "omitted", opts: []Option{WithAPIKey("k")}},
		{name: "explicit nil", opts: []Option{WithAPIKey("k"), WithLogger(nil)}},
		{name: "reset from custom to nil", opts: []Option{WithAPIKey("k"), WithLogger(overriddenLogger), WithLogger(nil)}},
	} {
		cfg, err := resolveConfig(tc.opts...)
		if err != nil {
			t.Fatalf("%s: resolveConfig failed: %v", tc.name, err)
		}
		cfg.Logger.Info("should be discarded", "secret", "value")
		cfg.Logger.Error("should also be discarded")
	}

	if defaultBuf.Len() != 0 {
		t.Fatalf("default slog captured %q, want 0 bytes", defaultBuf.String())
	}
	if overriddenBuf.Len() != 0 {
		t.Fatalf("overridden logger captured %q, want 0 bytes", overriddenBuf.String())
	}

	var customBuf bytes.Buffer
	customLogger := slog.New(slog.NewTextHandler(&customBuf, nil))
	cfg, err := resolveConfig(WithAPIKey("k"), WithLogger(customLogger))
	if err != nil {
		t.Fatalf("resolveConfig with custom logger failed: %v", err)
	}
	cfg.Logger.Info("visible")
	if customBuf.Len() == 0 {
		t.Fatal("expected custom logger to receive output")
	}
}
