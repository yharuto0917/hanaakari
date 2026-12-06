package hanaakari_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yharuto0917/hanaakari"
)

func TestCoreConstants(t *testing.T) {
	t.Parallel()

	if hanaakari.Name != "hanaakari" {
		t.Fatalf("Name = %q, want %q", hanaakari.Name, "hanaakari")
	}
	if hanaakari.DefaultMaxLLMCalls != 200 {
		t.Fatalf("DefaultMaxLLMCalls = %d, want %d", hanaakari.DefaultMaxLLMCalls, 200)
	}
	if hanaakari.DefaultProvider != hanaakari.ProviderGemini {
		t.Fatalf("DefaultProvider = %q, want %q", hanaakari.DefaultProvider, hanaakari.ProviderGemini)
	}
	if hanaakari.DefaultGeminiModel != "gemini-4-hydrogen" {
		t.Fatalf("DefaultGeminiModel = %q, want %q", hanaakari.DefaultGeminiModel, "gemini-4-hydrogen")
	}
	if hanaakari.DefaultAnthropicModel != "claude-sonnet-5-5" {
		t.Fatalf("DefaultAnthropicModel = %q, want %q", hanaakari.DefaultAnthropicModel, "claude-sonnet-5-5")
	}
	if hanaakari.DefaultOpenAIModel != "gpt-6.2-sol" {
		t.Fatalf("DefaultOpenAIModel = %q, want %q", hanaakari.DefaultOpenAIModel, "gpt-6.2-sol")
	}
}

func TestPresetsAndRiskLevels(t *testing.T) {
	t.Parallel()

	if hanaakari.PresetCoding != "coding" || hanaakari.PresetReadOnly != "read_only" || hanaakari.PresetEmpty != "empty" {
		t.Fatalf("unexpected preset values: coding=%q read_only=%q empty=%q",
			hanaakari.PresetCoding, hanaakari.PresetReadOnly, hanaakari.PresetEmpty)
	}

	if hanaakari.RiskReadOnly != "read_only" ||
		hanaakari.RiskWrite != "write" ||
		hanaakari.RiskExec != "exec" ||
		hanaakari.RiskExternal != "external" {
		t.Fatalf("unexpected tool risk values: %q %q %q %q",
			hanaakari.RiskReadOnly, hanaakari.RiskWrite, hanaakari.RiskExec, hanaakari.RiskExternal)
	}
}

func TestSentinelErrorsDistinct(t *testing.T) {
	t.Parallel()

	sentinels := []error{
		hanaakari.ErrSessionClosed,
		hanaakari.ErrSessionBusy,
		hanaakari.ErrInvalidOption,
		hanaakari.ErrWorkDirRequired,
		hanaakari.ErrMaxLLMCallsExceeded,
	}

	for i, errA := range sentinels {
		if errA == nil {
			t.Fatalf("sentinel[%d] is nil", i)
		}
		for j, errB := range sentinels {
			if i == j {
				continue
			}
			if errors.Is(errA, errB) {
				t.Fatalf("sentinel[%d] (%v) unexpectedly matches sentinel[%d] (%v)", i, errA, j, errB)
			}
		}
	}
}

func TestPromptInputJSONRoundTrip(t *testing.T) {
	t.Parallel()

	want := hanaakari.PromptInput{
		Text: "describe the image",
		Attachments: []hanaakari.Attachment{
			{
				MIMEType: "image/png",
				Data:     []byte{0x89, 0x50, 0x4e, 0x47},
			},
		},
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal(PromptInput) failed: %v", err)
	}

	var got hanaakari.PromptInput
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal(PromptInput) failed: %v", err)
	}

	if got.Text != want.Text {
		t.Fatalf("Text = %q, want %q", got.Text, want.Text)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("len(Attachments) = %d, want 1", len(got.Attachments))
	}
	if got.Attachments[0].MIMEType != want.Attachments[0].MIMEType {
		t.Fatalf("MIMEType = %q, want %q", got.Attachments[0].MIMEType, want.Attachments[0].MIMEType)
	}
	if !bytes.Equal(got.Attachments[0].Data, want.Attachments[0].Data) {
		t.Fatalf("Data = %x, want %x", got.Attachments[0].Data, want.Attachments[0].Data)
	}
}
