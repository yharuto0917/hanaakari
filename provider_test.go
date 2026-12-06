package hanaakari_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yharuto0917/hanaakari"
)

func TestDefaultModelForProvider(t *testing.T) {
	t.Parallel()

	tests := []struct {
		provider hanaakari.Provider
		want     string
	}{
		{provider: hanaakari.ProviderGemini, want: hanaakari.DefaultGeminiModel},
		{provider: hanaakari.ProviderAnthropic, want: hanaakari.DefaultAnthropicModel},
		{provider: hanaakari.ProviderOpenAI, want: hanaakari.DefaultOpenAIModel},
		{provider: hanaakari.Provider(""), want: ""},
		{provider: hanaakari.Provider("unknown"), want: ""},
	}

	for _, tc := range tests {
		if got := hanaakari.DefaultModelForProvider(tc.provider); got != tc.want {
			t.Errorf("DefaultModelForProvider(%q) = %q, want %q", tc.provider, got, tc.want)
		}
	}
}

func TestProviderConfigAPIKeyNotSerialized(t *testing.T) {
	t.Parallel()

	cfg := hanaakari.ProviderConfig{
		APIKey:    "super-secret-api-key",
		BaseURL:   "https://api.example.com/v1",
		OpenAIAPI: hanaakari.OpenAIAPIChatCompletions,
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal(ProviderConfig) failed: %v", err)
	}

	encoded := string(raw)
	if strings.Contains(encoded, "secret") || strings.Contains(encoded, cfg.APIKey) {
		t.Fatalf("marshaled ProviderConfig leaked APIKey: %s", encoded)
	}

	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("json.Unmarshal(map) failed: %v", err)
	}
	for k := range fields {
		if strings.EqualFold(k, "apikey") || strings.EqualFold(k, "api_key") {
			t.Fatalf("unexpected API key field %q in marshaled JSON: %s", k, encoded)
		}
	}

	var decoded hanaakari.ProviderConfig
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(ProviderConfig) failed: %v", err)
	}
	if decoded.APIKey != "" {
		t.Fatalf("decoded APIKey = %q, want empty", decoded.APIKey)
	}
	if decoded.BaseURL != cfg.BaseURL {
		t.Fatalf("decoded BaseURL = %q, want %q", decoded.BaseURL, cfg.BaseURL)
	}
	if decoded.OpenAIAPI != cfg.OpenAIAPI {
		t.Fatalf("decoded OpenAIAPI = %q, want %q", decoded.OpenAIAPI, cfg.OpenAIAPI)
	}
}

func TestProviderConfigUnmarshalIgnoresAPIKey(t *testing.T) {
	t.Parallel()

	input := `{"APIKey":"secret-from-json","api_key":"secret-from-json","base_url":"https://proxy.example.com","openai_api":"responses"}`

	var cfg hanaakari.ProviderConfig
	if err := json.Unmarshal([]byte(input), &cfg); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if cfg.APIKey != "" {
		t.Fatalf("APIKey = %q, want empty due to json:\"-\"", cfg.APIKey)
	}
	if cfg.BaseURL != "https://proxy.example.com" {
		t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, "https://proxy.example.com")
	}
	if cfg.OpenAIAPI != hanaakari.OpenAIAPIResponses {
		t.Fatalf("OpenAIAPI = %q, want %q", cfg.OpenAIAPI, hanaakari.OpenAIAPIResponses)
	}
}
