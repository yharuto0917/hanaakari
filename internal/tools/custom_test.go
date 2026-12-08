package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/yharuto0917/hanaakari/internal/tools"
)

type testAgentContext struct {
	agent.StrictContextMock
}

func (c *testAgentContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return nil
}

func newTestAgentContext(ctx context.Context) agent.Context {
	return &testAgentContext{
		StrictContextMock: agent.NewStrictContextMock(ctx),
	}
}

type runnableADKTool interface {
	Run(ctx agent.Context, args any) (map[string]any, error)
}

type requestProcessorADKTool interface {
	ProcessRequest(ctx agent.Context, req *model.LLMRequest) error
}

func runADKTool(t *testing.T, ctx context.Context, adkTool adktool.Tool, args map[string]any) (map[string]any, error) {
	t.Helper()

	rt, ok := adkTool.(runnableADKTool)
	if !ok {
		t.Fatalf("ADK tool %T does not implement Run", adkTool)
	}
	return rt.Run(newTestAgentContext(ctx), args)
}

type addInput struct {
	A int `json:"a"`
	B int `json:"b"`
}

type addOutput struct {
	Sum int `json:"sum"`
}

func TestNewCustomStructInputAndOutput(t *testing.T) {
	t.Parallel()

	def, err := tools.NewCustom(
		"add_numbers",
		"Adds two integers together.",
		tools.RiskReadOnly,
		func(_ context.Context, in addInput) (addOutput, error) {
			return addOutput{Sum: in.A + in.B}, nil
		},
	)
	if err != nil {
		t.Fatalf("NewCustom failed: %v", err)
	}
	if def.Name != "add_numbers" {
		t.Errorf("Name = %q, want %q", def.Name, "add_numbers")
	}
	if def.Description != "Adds two integers together." {
		t.Errorf("Description = %q, want %q", def.Description, "Adds two integers together.")
	}
	if def.Risk != tools.RiskReadOnly {
		t.Errorf("Risk = %q, want %q", def.Risk, tools.RiskReadOnly)
	}
	if def.ADKTool == nil {
		t.Fatal("ADKTool = nil, want non-nil")
	}

	// Verify portable FunctionDeclaration generation for all providers (F19/F20).
	rp, ok := def.ADKTool.(requestProcessorADKTool)
	if !ok {
		t.Fatalf("ADKTool %T does not implement ProcessRequest", def.ADKTool)
	}
	var req model.LLMRequest
	if err = rp.ProcessRequest(newTestAgentContext(t.Context()), &req); err != nil {
		t.Fatalf("ProcessRequest failed: %v", err)
	}
	if req.Config == nil || len(req.Config.Tools) != 1 || len(req.Config.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("unexpected packed tool config: %+v", req.Config)
	}
	decl := req.Config.Tools[0].FunctionDeclarations[0]
	if decl.Name != "add_numbers" || decl.Description != "Adds two integers together." {
		t.Errorf("declaration metadata = (%q, %q), want (add_numbers, Adds two integers together.)", decl.Name, decl.Description)
	}
	if decl.ParametersJsonSchema == nil {
		t.Error("ParametersJsonSchema = nil, want inferred JSON schema")
	} else {
		rawSchema, marshalErr := json.Marshal(decl.ParametersJsonSchema)
		if marshalErr != nil {
			t.Fatalf("json.Marshal(ParametersJsonSchema) failed: %v", marshalErr)
		}
		schemaStr := string(rawSchema)
		if !strings.Contains(schemaStr, `"a"`) || !strings.Contains(schemaStr, `"b"`) {
			t.Errorf("ParametersJsonSchema missing expected properties a/b: %s", schemaStr)
		}
	}
	if decl.ResponseJsonSchema == nil {
		t.Error("ResponseJsonSchema = nil, want inferred response JSON schema")
	} else {
		rawRespSchema, marshalErr := json.Marshal(decl.ResponseJsonSchema)
		if marshalErr != nil {
			t.Fatalf("json.Marshal(ResponseJsonSchema) failed: %v", marshalErr)
		}
		if !strings.Contains(string(rawRespSchema), `"sum"`) {
			t.Errorf("ResponseJsonSchema missing expected property sum: %s", string(rawRespSchema))
		}
	}

	got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"a": 7, "b": 35})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if sum, ok := got["sum"].(float64); !ok || sum != 42 {
		t.Fatalf("Run result = %#v, want sum=42", got)
	}
}

func TestNewCustomPointerStructInput(t *testing.T) {
	t.Parallel()

	t.Run("*struct input", func(t *testing.T) {
		t.Parallel()

		def, err := tools.NewCustom(
			"add_ptr",
			"Adds two integers from a pointer struct.",
			tools.RiskExternal,
			func(_ context.Context, in *addInput) (addOutput, error) {
				if in == nil {
					return addOutput{}, errors.New("nil input")
				}
				return addOutput{Sum: in.A + in.B}, nil
			},
		)
		if err != nil {
			t.Fatalf("NewCustom with *struct failed: %v", err)
		}

		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"a": 10, "b": 5})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if sum, ok := got["sum"].(float64); !ok || sum != 15 {
			t.Fatalf("Run result = %#v, want sum=15", got)
		}
	})

	t.Run("**struct input", func(t *testing.T) {
		t.Parallel()

		def, err := tools.NewCustom(
			"add_double_ptr",
			"Adds two integers from a double pointer struct.",
			tools.RiskExternal,
			func(_ context.Context, in **addInput) (addOutput, error) {
				if in == nil || *in == nil {
					return addOutput{}, errors.New("nil double pointer input")
				}
				return addOutput{Sum: (*in).A + (*in).B}, nil
			},
		)
		if err != nil {
			t.Fatalf("NewCustom with **struct failed: %v", err)
		}

		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"a": 3, "b": 4})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if sum, ok := got["sum"].(float64); !ok || sum != 7 {
			t.Fatalf("Run result = %#v, want sum=7", got)
		}
	})

	t.Run("*map[string]any input", func(t *testing.T) {
		t.Parallel()

		def, err := tools.NewCustom(
			"ptr_map",
			"Reads a key from a pointer to map.",
			tools.RiskReadOnly,
			func(_ context.Context, in *map[string]any) (string, error) {
				if in == nil {
					return "", errors.New("nil map pointer")
				}
				v, _ := (*in)["k"].(string)
				return v, nil
			},
		)
		if err != nil {
			t.Fatalf("NewCustom with *map[string]any failed: %v", err)
		}

		got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"k": "ok"})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if got["result"] != "ok" {
			t.Fatalf("Run result = %#v, want result=ok", got)
		}
	})
}

func TestNewCustomMapInputAndStringOutput(t *testing.T) {
	t.Parallel()

	def, err := tools.NewCustom(
		"format_kv",
		"Formats a key-value map into a string.",
		tools.RiskExternal,
		func(_ context.Context, in map[string]any) (string, error) {
			name, _ := in["name"].(string)
			return "hello " + name, nil
		},
	)
	if err != nil {
		t.Fatalf("NewCustom with map[string]any failed: %v", err)
	}

	got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{"name": "hanaakari"})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res, ok := got["result"].(string); !ok || res != "hello hanaakari" {
		t.Fatalf("Run result = %#v, want result=%q", got, "hello hanaakari")
	}
}

func TestNewCustomEmptyStructInput(t *testing.T) {
	t.Parallel()

	def, err := tools.NewCustom(
		"ping",
		"Returns pong.",
		tools.RiskReadOnly,
		func(_ context.Context, _ struct{}) (string, error) {
			return "pong", nil
		},
	)
	if err != nil {
		t.Fatalf("NewCustom with struct{} failed: %v", err)
	}

	got, err := runADKTool(t, t.Context(), def.ADKTool, map[string]any{})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if got["result"] != "pong" {
		t.Fatalf("Run result = %#v, want result=pong", got)
	}
}

func TestNewCustomErrorAndContextPropagation(t *testing.T) {
	t.Parallel()

	t.Run("handler error propagates", func(t *testing.T) {
		t.Parallel()

		wantErr := errors.New("upstream unavailable")
		def, err := tools.NewCustom(
			"failing_tool",
			"Always returns an error.",
			tools.RiskExternal,
			func(_ context.Context, _ addInput) (addOutput, error) {
				return addOutput{}, wantErr
			},
		)
		if err != nil {
			t.Fatalf("NewCustom failed: %v", err)
		}

		_, err = runADKTool(t, t.Context(), def.ADKTool, map[string]any{"a": 1, "b": 2})
		if !errors.Is(err, wantErr) {
			t.Fatalf("Run error = %v, want %v", err, wantErr)
		}
	})

	t.Run("context cancellation propagates to handler", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		def, err := tools.NewCustom(
			"blocking_tool",
			"Waits for context cancellation.",
			tools.RiskExternal,
			func(ctx context.Context, _ struct{}) (string, error) {
				close(started)
				<-ctx.Done()
				return "", ctx.Err()
			},
		)
		if err != nil {
			t.Fatalf("NewCustom failed: %v", err)
		}

		rt, ok := def.ADKTool.(runnableADKTool)
		if !ok {
			t.Fatalf("ADK tool %T does not implement Run", def.ADKTool)
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		errCh := make(chan error, 1)
		go func() {
			_, runErr := rt.Run(newTestAgentContext(ctx), map[string]any{})
			errCh <- runErr
		}()

		select {
		case <-started:
		case runErr := <-errCh:
			t.Fatalf("tool exited before starting: %v", runErr)
		}
		cancel()

		if runErr := <-errCh; !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run error after cancel = %v, want %v", runErr, context.Canceled)
		}
	})

	t.Run("context values propagate to handler", func(t *testing.T) {
		t.Parallel()

		type ctxKey struct{}
		def, err := tools.NewCustom(
			"read_ctx",
			"Reads a value from context.",
			tools.RiskReadOnly,
			func(ctx context.Context, _ struct{}) (string, error) {
				v, _ := ctx.Value(ctxKey{}).(string)
				return v, nil
			},
		)
		if err != nil {
			t.Fatalf("NewCustom failed: %v", err)
		}

		ctx := context.WithValue(t.Context(), ctxKey{}, "trace-123")
		got, err := runADKTool(t, ctx, def.ADKTool, map[string]any{})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if got["result"] != "trace-123" {
			t.Fatalf("Run result = %#v, want trace-123", got)
		}
	})
}

func TestNewCustomRejectsInvalidDefinitions(t *testing.T) {
	t.Parallel()

	noopStruct := func(_ context.Context, _ addInput) (string, error) { return "ok", nil }

	t.Run("invalid metadata and handler", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			toolName    string
			description string
			risk        tools.RiskLevel
			fn          func(context.Context, addInput) (string, error)
		}{
			{name: "empty name", toolName: "", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "whitespace-only name", toolName: "   ", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "leading space in name", toolName: " add", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "trailing space in name", toolName: "add ", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "space inside name", toolName: "add numbers", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "newline in name", toolName: "add\nnumbers", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "carriage return in name", toolName: "add\rnumbers", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "tab in name", toolName: "add\tnumbers", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "nul control char in name", toolName: "add\x00", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "del control char in name", toolName: "add\x7f", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "c1 control char in name", toolName: "add\u0085", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "invalid utf8 in name", toolName: "add\xff", description: "desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "empty description", toolName: "add", description: "", risk: tools.RiskExternal, fn: noopStruct},
			{name: "whitespace-only description", toolName: "add", description: " \n\t ", risk: tools.RiskExternal, fn: noopStruct},
			{name: "nul control char in description", toolName: "add", description: "bad\x00desc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "esc control char in description", toolName: "add", description: "bad\x1bdesc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "invalid utf8 in description", toolName: "add", description: "bad\xffdesc", risk: tools.RiskExternal, fn: noopStruct},
			{name: "empty risk", toolName: "add", description: "desc", risk: tools.RiskLevel(""), fn: noopStruct},
			{name: "unknown risk", toolName: "add", description: "desc", risk: tools.RiskLevel("danger"), fn: noopStruct},
			{name: "nil handler", toolName: "add", description: "desc", risk: tools.RiskExternal, fn: nil},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := tools.NewCustom(tc.toolName, tc.description, tc.risk, tc.fn)
				if !errors.Is(err, tools.ErrInvalidTool) {
					t.Fatalf("NewCustom(%q, %q, %q) err = %v, want %v", tc.toolName, tc.description, tc.risk, err, tools.ErrInvalidTool)
				}
			})
		}
	})

	t.Run("multiline description is allowed", func(t *testing.T) {
		t.Parallel()

		if _, err := tools.NewCustom("valid_name", "Line 1.\nLine 2.", tools.RiskReadOnly, noopStruct); err != nil {
			t.Fatalf("NewCustom with multiline description failed: %v", err)
		}
	})

	t.Run("F5 non-struct and non-map input types rejected", func(t *testing.T) {
		t.Parallel()

		if _, err := tools.NewCustom("str_in", "desc", tools.RiskExternal, func(_ context.Context, _ string) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("string input err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("slice_in", "desc", tools.RiskExternal, func(_ context.Context, _ []int) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("[]int input err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("int_in", "desc", tools.RiskExternal, func(_ context.Context, _ int) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("int input err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("ptr_str_in", "desc", tools.RiskExternal, func(_ context.Context, _ *string) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("*string input err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("any_in", "desc", tools.RiskExternal, func(_ context.Context, _ any) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("any input err = %v, want ErrInvalidTool", err)
		}
	})

	t.Run("unrepresentable schema types rejected at construction", func(t *testing.T) {
		t.Parallel()

		type badInput struct {
			Callback func() `json:"callback"`
		}
		if _, err := tools.NewCustom("bad_schema_in", "desc", tools.RiskExternal, func(_ context.Context, _ badInput) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("func field input err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("bad_schema_out", "desc", tools.RiskExternal, func(_ context.Context, _ addInput) (chan int, error) {
			return nil, nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("chan output err = %v, want ErrInvalidTool", err)
		}

		if _, err := tools.NewCustom("non_string_map_key", "desc", tools.RiskExternal, func(_ context.Context, _ map[int]string) (string, error) {
			return "", nil
		}); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("map[int]string input err = %v, want ErrInvalidTool", err)
		}
	})
}

func TestRegistryRegisterLookupDuplicateAndConcurrency(t *testing.T) {
	t.Parallel()

	readDef, err := tools.NewCustom("read_doc", "Reads a document.", tools.RiskReadOnly, func(_ context.Context, _ struct{}) (string, error) {
		return "doc", nil
	})
	if err != nil {
		t.Fatalf("NewCustom read_doc failed: %v", err)
	}
	writeDef, err := tools.NewCustom("write_doc", "Writes a document.", tools.RiskWrite, func(_ context.Context, _ struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewCustom write_doc failed: %v", err)
	}
	execDef, err := tools.NewCustom("run_job", "Runs a job.", tools.RiskExec, func(_ context.Context, _ struct{}) (string, error) {
		return "done", nil
	})
	if err != nil {
		t.Fatalf("NewCustom run_job failed: %v", err)
	}

	reg, err := tools.NewRegistry(readDef, writeDef)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	if err = reg.Register(execDef); err != nil {
		t.Fatalf("Register execDef failed: %v", err)
	}

	if reg.Len() != 3 {
		t.Fatalf("Len() = %d, want 3", reg.Len())
	}

	// Verify insertion order is preserved.
	adkTools := reg.ADKTools()
	if len(adkTools) != 3 {
		t.Fatalf("len(ADKTools()) = %d, want 3", len(adkTools))
	}
	gotNames := []string{adkTools[0].Name(), adkTools[1].Name(), adkTools[2].Name()}
	wantNames := []string{"read_doc", "write_doc", "run_job"}
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("ADKTools order = %v, want %v", gotNames, wantNames)
	}

	defs := reg.Definitions()
	if len(defs) != 3 || defs[0].Name != "read_doc" || defs[2].Name != "run_job" {
		t.Fatalf("Definitions() = %+v, unexpected order or contents", defs)
	}

	// Verify Get, LookupRisk, and Risk (including fail-closed RiskExternal default).
	if got, ok := reg.Get("write_doc"); !ok || got.Risk != tools.RiskWrite {
		t.Fatalf("Get(write_doc) = (%+v, %v), want RiskWrite, true", got, ok)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("Get(missing) = true, want false")
	}
	if risk, ok := reg.LookupRisk("run_job"); !ok || risk != tools.RiskExec {
		t.Fatalf("LookupRisk(run_job) = (%q, %v), want (%q, true)", risk, ok, tools.RiskExec)
	}
	if _, ok := reg.LookupRisk("missing"); ok {
		t.Fatal("LookupRisk(missing) = true, want false")
	}
	if risk := reg.Risk("read_doc"); risk != tools.RiskReadOnly {
		t.Fatalf("Risk(read_doc) = %q, want %q", risk, tools.RiskReadOnly)
	}
	if risk := reg.Risk("unregistered"); risk != tools.RiskExternal {
		t.Fatalf("Risk(unregistered) = %q, want fail-closed %q", risk, tools.RiskExternal)
	}

	// Duplicate registration must fail with ErrDuplicateTool and preserve original entry.
	dupDef, err := tools.NewCustom("read_doc", "Duplicate read.", tools.RiskExec, func(_ context.Context, _ struct{}) (string, error) {
		return "dup", nil
	})
	if err != nil {
		t.Fatalf("NewCustom dupDef failed: %v", err)
	}
	if err = reg.Register(dupDef); !errors.Is(err, tools.ErrDuplicateTool) {
		t.Fatalf("Register duplicate err = %v, want %v", err, tools.ErrDuplicateTool)
	}
	if risk := reg.Risk("read_doc"); risk != tools.RiskReadOnly {
		t.Fatalf("Risk(read_doc) after duplicate = %q, want original %q", risk, tools.RiskReadOnly)
	}

	// Concurrent writes (including duplicate races) and reads must be race-free.
	concurrentReg, err := tools.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry() failed: %v", err)
	}

	const numWriters = 8
	sharedDef, err := tools.NewCustom("contended", "Contended tool.", tools.RiskWrite, func(_ context.Context, _ struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("NewCustom contended failed: %v", err)
	}
	uniqueDefs := make([]tools.Definition, numWriters)
	for i := range numWriters {
		uniqueDefs[i], err = tools.NewCustom(fmt.Sprintf("worker_%d", i), "Worker tool.", tools.RiskReadOnly, func(_ context.Context, _ struct{}) (string, error) {
			return "ok", nil
		})
		if err != nil {
			t.Fatalf("NewCustom worker_%d failed: %v", i, err)
		}
	}

	var (
		wg            sync.WaitGroup
		sharedWins    atomic.Int32
		sharedDupErrs atomic.Int32
	)
	for i := range numWriters {
		def := uniqueDefs[i]
		wg.Go(func() {
			if regErr := concurrentReg.Register(def); regErr != nil {
				t.Errorf("Register(%s) failed: %v", def.Name, regErr)
			}
			if regErr := concurrentReg.Register(sharedDef); regErr == nil {
				sharedWins.Add(1)
			} else if errors.Is(regErr, tools.ErrDuplicateTool) {
				sharedDupErrs.Add(1)
			} else {
				t.Errorf("unexpected error registering sharedDef: %v", regErr)
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range 50 {
				_ = concurrentReg.Risk("contended")
				_ = concurrentReg.Risk("unknown")
				_, _ = concurrentReg.LookupRisk("contended")
				_, _ = concurrentReg.Get("worker_0")
				_ = concurrentReg.ADKTools()
				_ = concurrentReg.Definitions()
				_ = concurrentReg.Len()
			}
		})
	}
	wg.Wait()

	if sharedWins.Load() != 1 || sharedDupErrs.Load() != numWriters-1 {
		t.Fatalf("sharedDef registration wins=%d dupErrs=%d, want 1 and %d", sharedWins.Load(), sharedDupErrs.Load(), numWriters-1)
	}
	if concurrentReg.Len() != numWriters+1 {
		t.Fatalf("concurrentReg.Len() = %d, want %d", concurrentReg.Len(), numWriters+1)
	}
}

func TestRegistryValidationAndEdgeCases(t *testing.T) {
	t.Parallel()

	validDef, err := tools.NewCustom("alpha", "Alpha tool.", tools.RiskReadOnly, func(_ context.Context, _ struct{}) (string, error) {
		return "a", nil
	})
	if err != nil {
		t.Fatalf("NewCustom failed: %v", err)
	}

	t.Run("NewRegistry rejects duplicates", func(t *testing.T) {
		t.Parallel()

		_, err := tools.NewRegistry(validDef, validDef)
		if !errors.Is(err, tools.ErrDuplicateTool) {
			t.Fatalf("NewRegistry duplicate err = %v, want %v", err, tools.ErrDuplicateTool)
		}
	})

	t.Run("invalid definitions rejected", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			def  tools.Definition
		}{
			{
				name: "nil ADKTool",
				def:  tools.Definition{Name: "x", Description: "d", Risk: tools.RiskReadOnly},
			},
			{
				name: "mismatched name",
				def:  tools.Definition{Name: "other", Description: validDef.Description, Risk: tools.RiskReadOnly, ADKTool: validDef.ADKTool},
			},
			{
				name: "mismatched description",
				def:  tools.Definition{Name: validDef.Name, Description: "other", Risk: tools.RiskReadOnly, ADKTool: validDef.ADKTool},
			},
			{
				name: "invalid risk",
				def:  tools.Definition{Name: validDef.Name, Description: validDef.Description, Risk: tools.RiskLevel("bad"), ADKTool: validDef.ADKTool},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				reg, regErr := tools.NewRegistry()
				if regErr != nil {
					t.Fatalf("NewRegistry() failed: %v", regErr)
				}
				if regErr = reg.Register(tc.def); !errors.Is(regErr, tools.ErrInvalidTool) {
					t.Fatalf("Register(%s) err = %v, want %v", tc.name, regErr, tools.ErrInvalidTool)
				}
			})
		}
	})

	t.Run("omitted name and description infer from ADKTool", func(t *testing.T) {
		t.Parallel()

		var zeroReg tools.Registry
		if err := zeroReg.Register(tools.Definition{Risk: tools.RiskWrite, ADKTool: validDef.ADKTool}); err != nil {
			t.Fatalf("zero-value Registry.Register failed: %v", err)
		}
		got, ok := zeroReg.Get("alpha")
		if !ok || got.Description != "Alpha tool." || got.Risk != tools.RiskWrite {
			t.Fatalf("Get(alpha) = (%+v, %v), want inferred metadata", got, ok)
		}
	})

	t.Run("nil registry behaves safely", func(t *testing.T) {
		t.Parallel()

		var nilReg *tools.Registry
		if err := nilReg.Register(validDef); !errors.Is(err, tools.ErrInvalidTool) {
			t.Fatalf("nil Register err = %v, want %v", err, tools.ErrInvalidTool)
		}
		if _, ok := nilReg.Get("alpha"); ok {
			t.Fatal("nil Get = true, want false")
		}
		if _, ok := nilReg.LookupRisk("alpha"); ok {
			t.Fatal("nil LookupRisk = true, want false")
		}
		if risk := nilReg.Risk("alpha"); risk != tools.RiskExternal {
			t.Fatalf("nil Risk = %q, want %q", risk, tools.RiskExternal)
		}
		if nilReg.Len() != 0 || nilReg.ADKTools() != nil || nilReg.Definitions() != nil {
			t.Fatal("nil Registry accessors should return empty/nil values")
		}
	})
}
