package wire

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestParseAnthropicMessages_MixedToolResults(t *testing.T) {
	const toolResult = `{"type":"tool_result","tool_use_id":"a","is_error":true,"content":[{"type":"text","text":"first"},{"type":"image"},{"type":"text","text":" second"}]}`
	tool := core.Part{Type: core.PartToolResult, ToolResult: &core.ToolResult{ID: "a", Content: "first second", IsError: true}}
	got, err := ParseAnthropicMessages([]AnthropicMessage{
		{Role: " USER ", Content: json.RawMessage(`[
			{"type":"text","text":"before"}, ` + toolResult + `,
			{"type":"text","text":"after"}, {"type":"tool_result","tool_use_id":"b","content":{}},
			{"type":"text","text":""}, {"type":"unknown"}
		]`)},
		{Role: "assistant", Content: json.RawMessage(`[` + toolResult + `,{"type":"tool_use","id":"c","name":"read"}]`)},
	})
	must.NoErr(t, err, "ParseAnthropicMessages")
	want := []core.Message{
		{Role: core.RoleTool, Parts: []core.Part{
			tool, {Type: core.PartToolResult, ToolResult: &core.ToolResult{ID: "b"}},
		}},
		{Role: core.RoleUser, Parts: []core.Part{
			{Type: core.PartText, Text: "before"}, {Type: core.PartText, Text: "after"},
		}},
		{Role: core.RoleAssistant, Parts: []core.Part{
			tool, {Type: core.PartToolCall, ToolCall: &core.ToolCall{ID: "c", Name: "read", Arguments: json.RawMessage(`{}`)}},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages = %#v, want %#v", got, want)
	}
}

func TestParseAnthropicMessages_RoleValidationOrder(t *testing.T) {
	for _, tc := range []struct {
		name, content, wantErr string
	}{
		{name: "no supported parts", content: `[{"type":"text"},{"type":"unknown"}]`},
		{name: "empty shorthand", content: `""`, wantErr: "unsupported message role: other"},
		{name: "null shorthand", content: `null`, wantErr: "unsupported message role: other"},
		{name: "invalid content", content: `{}`, wantErr: "invalid content for other message"},
		{name: "invalid image", content: `[{"type":"image"}]`, wantErr: "image attachment source is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseAnthropicMessages([]AnthropicMessage{{Role: " OTHER ", Content: json.RawMessage(tc.content)}})
			if tc.wantErr == "" {
				must.NoErr(t, err, "ParseAnthropicMessages")
				if got == nil || len(got) != 0 {
					t.Fatalf("messages = %#v, want non-nil empty slice", got)
				}
				return
			}
			if got != nil || err == nil || err.Error() != tc.wantErr {
				t.Fatalf("messages = %#v, error = %v, want nil messages and %q", got, err, tc.wantErr)
			}
		})
	}
}
