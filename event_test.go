package hanaakari_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/yharuto0917/hanaakari"
)

func TestEventKindConstants(t *testing.T) {
	t.Parallel()

	tests := []struct {
		got  hanaakari.EventKind
		want hanaakari.EventKind
	}{
		{hanaakari.EventTextDelta, "text_delta"},
		{hanaakari.EventThoughtDelta, "thought_delta"},
		{hanaakari.EventToolStart, "tool_start"},
		{hanaakari.EventToolResult, "tool_result"},
		{hanaakari.EventTurnStart, "turn_start"},
		{hanaakari.EventTurnEnd, "turn_end"},
	}

	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("EventKind = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestEventJSONRoundTripFull(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 7, 1, 2, 3, 456000000, time.UTC)
	want := hanaakari.Event{
		Kind:       hanaakari.EventToolResult,
		Timestamp:  ts,
		SessionID:  "sess-123",
		EntryID:    "entry-456",
		Turn:       2,
		Text:       "completed",
		ToolCallID: "call-789",
		ToolName:   "read",
		ToolArgs:   json.RawMessage(`{"path":"main.go"}`),
		ToolOutput: json.RawMessage(`{"content":"package main"}`),
		ToolError:  "permission denied",
		IsError:    true,
		Usage: &hanaakari.TokenUsage{
			InputTokens:   100,
			OutputTokens:  50,
			ThoughtTokens: 25,
		},
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal(Event) failed: %v", err)
	}

	var got hanaakari.Event
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal(Event) failed: %v", err)
	}

	if got.Kind != want.Kind {
		t.Errorf("Kind = %q, want %q", got.Kind, want.Kind)
	}
	if !got.Timestamp.Equal(want.Timestamp) {
		t.Errorf("Timestamp = %v, want %v", got.Timestamp, want.Timestamp)
	}
	if got.SessionID != want.SessionID {
		t.Errorf("SessionID = %q, want %q", got.SessionID, want.SessionID)
	}
	if got.EntryID != want.EntryID {
		t.Errorf("EntryID = %q, want %q", got.EntryID, want.EntryID)
	}
	if got.Turn != want.Turn {
		t.Errorf("Turn = %d, want %d", got.Turn, want.Turn)
	}
	if got.Text != want.Text {
		t.Errorf("Text = %q, want %q", got.Text, want.Text)
	}
	if got.ToolCallID != want.ToolCallID {
		t.Errorf("ToolCallID = %q, want %q", got.ToolCallID, want.ToolCallID)
	}
	if got.ToolName != want.ToolName {
		t.Errorf("ToolName = %q, want %q", got.ToolName, want.ToolName)
	}
	if !bytes.Equal(got.ToolArgs, want.ToolArgs) {
		t.Errorf("ToolArgs = %s, want %s", got.ToolArgs, want.ToolArgs)
	}
	if !bytes.Equal(got.ToolOutput, want.ToolOutput) {
		t.Errorf("ToolOutput = %s, want %s", got.ToolOutput, want.ToolOutput)
	}
	if got.ToolError != want.ToolError {
		t.Errorf("ToolError = %q, want %q", got.ToolError, want.ToolError)
	}
	if got.IsError != want.IsError {
		t.Errorf("IsError = %v, want %v", got.IsError, want.IsError)
	}
	if got.Usage == nil {
		t.Fatal("Usage = nil, want non-nil")
	}
	if *got.Usage != *want.Usage {
		t.Errorf("Usage = %+v, want %+v", *got.Usage, *want.Usage)
	}
}

func TestEventJSONOmitsEmptyOptionalFields(t *testing.T) {
	t.Parallel()

	ev := hanaakari.Event{
		Kind:      hanaakari.EventTurnStart,
		Timestamp: time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC),
	}

	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("json.Marshal(Event) failed: %v", err)
	}

	var fields map[string]any
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("json.Unmarshal(map) failed: %v", err)
	}

	if len(fields) != 2 {
		t.Fatalf("expected only kind and timestamp fields, got %v", fields)
	}
	if fields["kind"] != string(hanaakari.EventTurnStart) {
		t.Fatalf("kind = %v, want %q", fields["kind"], hanaakari.EventTurnStart)
	}
	if _, ok := fields["timestamp"]; !ok {
		t.Fatalf("missing timestamp field in %v", fields)
	}
}
