package testutil

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/term-llm/term-llm/internal/llm/core"
)

// MockTool is a configurable tool for testing.
type MockTool struct {
	SpecData  core.ToolSpec
	Exposure  core.CodeModeExposure
	ExecuteFn func(ctx context.Context, args json.RawMessage) (core.ToolOutput, error)
	PreviewFn func(args json.RawMessage) string

	mu          sync.Mutex
	invocations []MockToolInvocation
}

// MockToolInvocation records a single tool invocation.
type MockToolInvocation struct {
	Args   json.RawMessage
	Output core.ToolOutput
	Result string // Shortcut for Output.Content
	Error  error
}

// Spec implements llm.Tool.
func (m *MockTool) Spec() core.ToolSpec {
	return m.SpecData
}

// Execute implements llm.Tool.
func (m *MockTool) Execute(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
	if m.ExecuteFn == nil {
		return core.ToolOutput{}, nil
	}
	result, err := m.ExecuteFn(ctx, args)
	// Parallel calls may finish together. Only serialize recording, not ExecuteFn.
	m.mu.Lock()
	m.invocations = append(m.invocations, MockToolInvocation{
		Args:   args,
		Output: result,
		Result: result.Content,
		Error:  err,
	})
	m.mu.Unlock()
	return result, err
}

// Preview implements llm.Tool.
func (m *MockTool) Preview(args json.RawMessage) string {
	if m.PreviewFn == nil {
		return ""
	}
	return m.PreviewFn(args)
}

// NewMockTool creates a mock tool with the given name that returns a fixed result.
func NewMockTool(name string, result string) *MockTool {
	return &MockTool{
		SpecData: core.ToolSpec{
			Name:        name,
			Description: "Mock tool: " + name,
			Schema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		ExecuteFn: func(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
			return core.TextOutput(result), nil
		},
	}
}

// NewMockToolWithSchema creates a mock tool with a custom schema.
func NewMockToolWithSchema(name, description string, schema map[string]interface{}, executeFn func(ctx context.Context, args json.RawMessage) (core.ToolOutput, error)) *MockTool {
	return &MockTool{
		SpecData: core.ToolSpec{
			Name:        name,
			Description: description,
			Schema:      schema,
		},
		ExecuteFn: executeFn,
	}
}

// InvocationCount returns the number of times the tool was invoked.
func (m *MockTool) InvocationCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.invocations)
}

// LastArgs returns the arguments from the last invocation, or nil if never invoked.
func (m *MockTool) LastArgs() json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.invocations) == 0 {
		return nil
	}
	return m.invocations[len(m.invocations)-1].Args
}

// CodeModeExposure lets each fixture explicitly opt into script composition.
// The default remains denied, just like an undeclared production tool.
func (m *MockTool) CodeModeExposure() core.CodeModeExposure {
	return m.Exposure
}
