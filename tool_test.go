package hanaakari

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/yharuto0917/hanaakari/internal/tools"
)

type testToolAgentContext struct {
	agent.StrictContextMock
}

func (c *testToolAgentContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return nil
}

type runnableTool interface {
	Run(ctx agent.Context, args any) (map[string]any, error)
}

func prepareRunnableTool(t *testing.T, tl Tool) runnableTool {
	t.Helper()

	def, err := extractToolDefinition(tl)
	if err != nil {
		t.Fatalf("extractToolDefinition(%q) failed: %v", tl.Name(), err)
	}
	rt, ok := def.ADKTool.(runnableTool)
	if !ok {
		t.Fatalf("ADKTool %T does not implement Run", def.ADKTool)
	}
	return rt
}

func executeRegisteredTool(t *testing.T, ctx context.Context, tl Tool, args map[string]any) (map[string]any, error) {
	t.Helper()

	rt := prepareRunnableTool(t, tl)
	agentCtx := &testToolAgentContext{
		StrictContextMock: agent.NewStrictContextMock(ctx),
	}
	return rt.Run(agentCtx, args)
}

type structIn struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
}

type structOut struct {
	Repeated string `json:"repeated"`
}

func TestNewToolStructInStructOutExecutionAndErrors(t *testing.T) {
	t.Parallel()

	tl := NewTool(
		"repeat_text",
		"Repeats text count times.",
		func(_ context.Context, in structIn) (structOut, error) {
			if in.Count < 0 {
				return structOut{}, errors.New("count must be non-negative")
			}
			return structOut{Repeated: strings.Repeat(in.Text, in.Count)}, nil
		},
	)

	if tl.Name() != "repeat_text" {
		t.Errorf("Name() = %q, want %q", tl.Name(), "repeat_text")
	}
	if tl.Description() != "Repeats text count times." {
		t.Errorf("Description() = %q, want %q", tl.Description(), "Repeats text count times.")
	}
	if tl.Risk() != RiskExternal {
		t.Errorf("default Risk() = %q, want %q", tl.Risk(), RiskExternal)
	}

	cfg, err := resolveConfig(WithAPIKey("k"), WithTools(tl))
	if err != nil {
		t.Fatalf("resolveConfig with valid tool failed: %v", err)
	}
	if len(cfg.Tools) != 1 {
		t.Fatalf("len(cfg.Tools) = %d, want 1", len(cfg.Tools))
	}

	got, err := executeRegisteredTool(t, t.Context(), cfg.Tools[0], map[string]any{
		"text":  "hi",
		"count": 3,
	})
	if err != nil {
		t.Fatalf("tool execution failed: %v", err)
	}
	if got["repeated"] != "hihihi" {
		t.Fatalf("tool output = %#v, want repeated=hihihi", got)
	}

	_, err = executeRegisteredTool(t, t.Context(), cfg.Tools[0], map[string]any{
		"text":  "hi",
		"count": -1,
	})
	if err == nil || !strings.Contains(err.Error(), "count must be non-negative") {
		t.Fatalf("tool error = %v, want error containing %q", err, "count must be non-negative")
	}
}

func TestNewToolMapInStringOutAndContextCancellation(t *testing.T) {
	t.Parallel()

	t.Run("map[string]any input and string output", func(t *testing.T) {
		t.Parallel()

		tl := NewTool(
			"lookup_env_style",
			"Extracts a key from a map input.",
			func(_ context.Context, in map[string]any) (string, error) {
				v, _ := in["key"].(string)
				return "value:" + v, nil
			},
			WithToolRisk(RiskReadOnly),
		)

		if tl.Risk() != RiskReadOnly {
			t.Fatalf("Risk() = %q, want %q", tl.Risk(), RiskReadOnly)
		}
		if _, err := resolveConfig(WithAPIKey("k"), WithTools(tl)); err != nil {
			t.Fatalf("resolveConfig failed: %v", err)
		}

		got, err := executeRegisteredTool(t, t.Context(), tl, map[string]any{"key": "alpha"})
		if err != nil {
			t.Fatalf("tool execution failed: %v", err)
		}
		if got["result"] != "value:alpha" {
			t.Fatalf("tool output = %#v, want result=value:alpha", got)
		}
	})

	t.Run("pointer struct and pointer map inputs succeed", func(t *testing.T) {
		t.Parallel()

		ptrStructTool := NewTool(
			"repeat_ptr",
			"Repeats text from a pointer struct.",
			func(_ context.Context, in *structIn) (structOut, error) {
				if in == nil {
					return structOut{}, errors.New("nil struct pointer")
				}
				return structOut{Repeated: strings.Repeat(in.Text, in.Count)}, nil
			},
		)
		ptrMapTool := NewTool(
			"lookup_ptr_map",
			"Reads a value from a pointer map.",
			func(_ context.Context, in *map[string]any) (string, error) {
				if in == nil {
					return "", errors.New("nil map pointer")
				}
				v, _ := (*in)["key"].(string)
				return v, nil
			},
		)

		if _, err := resolveConfig(WithAPIKey("k"), WithTools(ptrStructTool, ptrMapTool)); err != nil {
			t.Fatalf("resolveConfig with pointer input tools failed: %v", err)
		}

		gotStruct, err := executeRegisteredTool(t, t.Context(), ptrStructTool, map[string]any{"text": "ab", "count": 2})
		if err != nil {
			t.Fatalf("pointer struct tool failed: %v", err)
		}
		if gotStruct["repeated"] != "abab" {
			t.Fatalf("pointer struct output = %#v, want repeated=abab", gotStruct)
		}

		gotMap, err := executeRegisteredTool(t, t.Context(), ptrMapTool, map[string]any{"key": "beta"})
		if err != nil {
			t.Fatalf("pointer map tool failed: %v", err)
		}
		if gotMap["result"] != "beta" {
			t.Fatalf("pointer map output = %#v, want result=beta", gotMap)
		}
	})

	t.Run("ctx cancellation propagates through NewTool", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		tl := NewTool(
			"wait_cancel",
			"Blocks until context cancellation.",
			func(ctx context.Context, _ map[string]any) (string, error) {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			},
		)
		rt := prepareRunnableTool(t, tl)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		errCh := make(chan error, 1)
		go func() {
			agentCtx := &testToolAgentContext{
				StrictContextMock: agent.NewStrictContextMock(ctx),
			}
			_, runErr := rt.Run(agentCtx, map[string]any{})
			errCh <- runErr
		}()

		select {
		case <-started:
		case runErr := <-errCh:
			t.Fatalf("tool exited before starting: %v", runErr)
		}
		cancel()

		if runErr := <-errCh; !errors.Is(runErr, context.Canceled) {
			t.Fatalf("canceled tool error = %v, want %v", runErr, context.Canceled)
		}
	})
}

func TestWithToolRiskOverrideAndLastWins(t *testing.T) {
	t.Parallel()

	// Verify 1:1 string value parity between public ToolRiskLevel and internal tools.RiskLevel.
	if string(RiskReadOnly) != string(tools.RiskReadOnly) ||
		string(RiskWrite) != string(tools.RiskWrite) ||
		string(RiskExec) != string(tools.RiskExec) ||
		string(RiskExternal) != string(tools.RiskExternal) {
		t.Fatal("ToolRiskLevel constants diverged from internal tools.RiskLevel constants")
	}

	cases := []struct {
		name string
		opts []ToolOption
		want ToolRiskLevel
	}{
		{name: "default", opts: nil, want: RiskExternal},
		{name: "read_only", opts: []ToolOption{WithToolRisk(RiskReadOnly)}, want: RiskReadOnly},
		{name: "write", opts: []ToolOption{WithToolRisk(RiskWrite)}, want: RiskWrite},
		{name: "exec", opts: []ToolOption{WithToolRisk(RiskExec)}, want: RiskExec},
		{name: "external", opts: []ToolOption{WithToolRisk(RiskExternal)}, want: RiskExternal},
		{name: "last wins", opts: []ToolOption{WithToolRisk(RiskReadOnly), WithToolRisk(RiskExec)}, want: RiskExec},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tl := NewTool(
				"risk_tool",
				"Tests risk level overrides.",
				func(_ context.Context, _ structIn) (structOut, error) {
					return structOut{}, nil
				},
				tc.opts...,
			)
			if tl.Risk() != tc.want {
				t.Fatalf("Risk() = %q, want %q", tl.Risk(), tc.want)
			}

			def, err := extractToolDefinition(tl)
			if err != nil {
				t.Fatalf("extractToolDefinition failed: %v", err)
			}
			if def.Risk != tools.RiskLevel(tc.want) {
				t.Fatalf("Definition.Risk = %q, want %q", def.Risk, tc.want)
			}
		})
	}
}

func TestNewToolRejectsInvalidOptionsAndTypes(t *testing.T) {
	t.Parallel()

	validFn := func(_ context.Context, _ structIn) (structOut, error) { return structOut{}, nil }

	cases := []struct {
		name string
		tool Tool
	}{
		{
			name: "F5 string input rejected",
			tool: NewTool("bad_string", "desc", func(_ context.Context, _ string) (string, error) {
				return "", nil
			}),
		},
		{
			name: "F5 []int input rejected",
			tool: NewTool("bad_slice", "desc", func(_ context.Context, _ []int) (string, error) {
				return "", nil
			}),
		},
		{
			name: "non-string map key input rejected",
			tool: NewTool("bad_map_key", "desc", func(_ context.Context, _ map[int]string) (string, error) {
				return "", nil
			}),
		},
		{
			name: "empty name rejected",
			tool: NewTool("", "desc", validFn),
		},
		{
			name: "control character in name rejected",
			tool: NewTool("bad\x00name", "desc", validFn),
		},
		{
			name: "invalid utf8 in name rejected",
			tool: NewTool("bad\xffname", "desc", validFn),
		},
		{
			name: "whitespace in name rejected",
			tool: NewTool("bad name", "desc", validFn),
		},
		{
			name: "empty description rejected",
			tool: NewTool("no_desc", "   ", validFn),
		},
		{
			name: "control character in description rejected",
			tool: NewTool("bad_desc_ctrl", "bad\x00desc", validFn),
		},
		{
			name: "nil function rejected",
			tool: NewTool[structIn, structOut]("nil_fn", "desc", nil),
		},
		{
			name: "unsupported tool risk rejected",
			tool: NewTool("bad_risk", "desc", validFn, WithToolRisk(ToolRiskLevel("admin"))),
		},
		{
			name: "invalid risk followed by valid risk still rejected",
			tool: NewTool("bad_then_good_risk", "desc", validFn, WithToolRisk(ToolRiskLevel("admin")), WithToolRisk(RiskReadOnly)),
		},
		{
			name: "nil ToolOption rejected",
			tool: NewTool("nil_opt", "desc", validFn, nil),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := resolveConfig(WithAPIKey("k"), WithTools(tc.tool)); !errors.Is(err, ErrInvalidOption) {
				t.Fatalf("resolveConfig error = %v, want %v", err, ErrInvalidOption)
			}
			if _, err := extractToolDefinition(tc.tool); !errors.Is(err, ErrInvalidOption) {
				t.Fatalf("extractToolDefinition error = %v, want %v", err, ErrInvalidOption)
			}
		})
	}
}

func TestResolveConfigRejectsDuplicateToolNames(t *testing.T) {
	t.Parallel()

	t1 := NewTool("dup_tool", "first", func(_ context.Context, _ structIn) (structOut, error) {
		return structOut{}, nil
	})
	t2 := NewTool("dup_tool", "second", func(_ context.Context, _ structIn) (structOut, error) {
		return structOut{}, nil
	})

	cases := []struct {
		name string
		opts []Option
	}{
		{
			name: "within single WithTools call",
			opts: []Option{WithAPIKey("k"), WithTools(t1, t2)},
		},
		{
			name: "across multiple WithTools calls",
			opts: []Option{WithAPIKey("k"), WithTools(t1), WithTools(t2)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := resolveConfig(tc.opts...)
			if !errors.Is(err, ErrInvalidOption) {
				t.Fatalf("resolveConfig duplicate tools err = %v, want %v", err, ErrInvalidOption)
			}
			if !errors.Is(err, tools.ErrDuplicateTool) {
				t.Fatalf("resolveConfig duplicate tools err = %v, want wrapped %v", err, tools.ErrDuplicateTool)
			}
		})
	}
}

func TestRegistryCollisionFromNewTool(t *testing.T) {
	t.Parallel()

	t1 := NewTool("shared_name", "first", func(_ context.Context, _ structIn) (structOut, error) {
		return structOut{}, nil
	}, WithToolRisk(RiskReadOnly))
	t2 := NewTool("shared_name", "second", func(_ context.Context, _ structIn) (structOut, error) {
		return structOut{}, nil
	}, WithToolRisk(RiskWrite))

	d1, err := extractToolDefinition(t1)
	if err != nil {
		t.Fatalf("extractToolDefinition(t1) failed: %v", err)
	}
	d2, err := extractToolDefinition(t2)
	if err != nil {
		t.Fatalf("extractToolDefinition(t2) failed: %v", err)
	}

	reg, err := tools.NewRegistry(d1)
	if err != nil {
		t.Fatalf("NewRegistry(d1) failed: %v", err)
	}
	if err = reg.Register(d2); !errors.Is(err, tools.ErrDuplicateTool) {
		t.Fatalf("Register(d2) err = %v, want %v", err, tools.ErrDuplicateTool)
	}
	if got := reg.Risk("shared_name"); got != tools.RiskReadOnly {
		t.Fatalf("Registry.Risk(shared_name) = %q, want %q", got, tools.RiskReadOnly)
	}
}

func TestGoDocNewToolDoesNotExposeADKOrSDKTypes(t *testing.T) {
	t.Parallel()

	forbidden := []string{
		"google.golang.org/adk",
		"google.golang.org/genai",
		"anthropic-sdk-go",
		"openai-go",
		"functiontool",
		"agent.Context",
		"jsonschema",
		"internal/tools",
	}

	cases := []struct {
		name     string
		target   string
		mustHave string
	}{
		{
			name:     "NewTool symbol",
			target:   "github.com/yharuto0917/hanaakari.NewTool",
			mustHave: "func NewTool[In any, Out any]",
		},
		{
			name:     "root package public surface",
			target:   "github.com/yharuto0917/hanaakari",
			mustHave: "func WithToolRisk(risk ToolRiskLevel) ToolOption",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), "go", "doc", tc.target)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("go doc %s failed: %v\nstdout:\n%s\nstderr:\n%s", tc.target, err, stdout.String(), stderr.String())
			}

			doc := stdout.String()
			if !strings.Contains(doc, tc.mustHave) {
				t.Fatalf("unexpected go doc %s stdout:\n%s\nstderr:\n%s", tc.target, doc, stderr.String())
			}
			for _, token := range forbidden {
				if strings.Contains(doc, token) {
					t.Errorf("go doc %s leaked forbidden type/package %q:\n%s", tc.target, token, doc)
				}
			}
		})
	}
}
