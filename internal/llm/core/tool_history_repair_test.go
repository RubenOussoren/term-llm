package core

import (
	"reflect"
	"testing"
)

func TestSanitizeToolHistoryPairsRepeatedIDsInOrder(t *testing.T) {
	first := Message{Role: RoleAssistant, Parts: []Part{{
		Type: PartToolCall, ToolCall: &ToolCall{ID: " shared ", Name: "read", Arguments: []byte(`{"path":"first"}`)},
	}}}
	text := Part{Type: PartText, Text: "Checking another file"}
	second := Message{Role: RoleAssistant, Parts: []Part{
		text,
		{Type: PartToolCall, ToolCall: &ToolCall{ID: "shared", Name: "read", Arguments: []byte(`{"path":"second"}`)}},
	}}
	result := ToolErrorMessage("shared", "read", "file missing", nil)

	// One result for a reused ID completes the earlier call, even if the
	// original ID was padded and the result reports a tool failure.
	want := []Message{
		first,
		{Role: RoleAssistant, Parts: []Part{
			text,
			{Type: PartText, Text: `[tool call interrupted — id:shared name:read args:{"path":"second"}]`},
		}},
		result,
	}
	if got := SanitizeToolHistory([]Message{first, second, result}); !reflect.DeepEqual(got, want) {
		t.Fatalf("repaired history = %+v\nwant %+v", got, want)
	}
}

func TestSanitizeToolHistoryDropsUnusableToolParts(t *testing.T) {
	call := Part{Type: PartToolCall, ToolCall: &ToolCall{ID: "call", Name: "read"}}
	result := ToolResultMessage("call", "read", "fresh result", nil).Parts[0]
	text := Part{Type: PartText, Text: "Result details"}
	instruction := RequestOnlyText(RoleDeveloper, "keep this instruction")
	instruction.CacheAnchor = true
	messages := []Message{
		ToolResultMessage("call", "read", "stale result before call", nil),
		{Role: RoleAssistant, Parts: []Part{
			{Type: PartToolCall},
			{Type: PartToolCall, ToolCall: &ToolCall{ID: " \t", Name: "read"}},
		}},
		instruction,
		{Role: RoleAssistant, Parts: []Part{call}},
		{Role: RoleTool, Parts: []Part{
			{Type: PartToolResult},
			text,
			{Type: PartToolResult, ToolResult: &ToolResult{ID: " "}},
			result,
		}},
	}
	want := []Message{
		instruction,
		{Role: RoleAssistant, Parts: []Part{call}},
		{Role: RoleTool, Parts: []Part{text, result}},
	}
	if got := SanitizeToolHistory(messages); !reflect.DeepEqual(got, want) {
		t.Fatalf("repaired history = %+v\nwant %+v", got, want)
	}
}
