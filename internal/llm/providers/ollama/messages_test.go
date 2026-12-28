package ollama

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
)

func TestBuildOllamaMessagesDeveloperSkipsToolImageFallback(t *testing.T) {
	developer := func(text string) core.Message {
		return core.Message{Role: core.RoleDeveloper, Parts: []core.Part{{Type: core.PartText, Text: text}}}
	}
	messages := []core.Message{
		developer("first"),
		core.SystemText("system"),
		{Role: core.RoleAssistant, Parts: []core.Part{{
			Type:     core.PartToolCall,
			ToolCall: &core.ToolCall{ID: "call-1", Name: "inspect", Arguments: json.RawMessage(`{`)},
		}}},
		core.ToolResultMessageFromOutput("call-1", "inspect", core.ToolOutput{
			ContentParts: []core.ToolContentPart{
				{Type: core.ToolContentPartImageData, ImageData: &core.ToolImageData{MediaType: "image/png", Base64: "aGVsbG8="}},
				{Type: core.ToolContentPartImageData, ImageData: &core.ToolImageData{MediaType: "image/png", Base64: "invalid"}},
			},
		}, nil),
		developer(""),
		developer("second"),
		{Role: core.RoleUser}, // Even an empty source user turn consumes the instructions.
		core.UserText("next"),
		developer("trailing"),
	}
	want := []ollamaChatMsg{
		{Role: "system", Content: "system"},
		{Role: "assistant", ToolCalls: []ollamaToolCall{{Function: ollamaToolCallFn{Name: "inspect", Arguments: json.RawMessage(`{}`)}}}},
		{Role: "tool", Content: "[Ollama omitted 1 invalid or unsupported tool-result image(s).]"},
		{Role: "user", Content: `Image(s) returned by tool(s) "inspect".`, Images: []string{"aGVsbG8="}},
		{Role: "user", Content: "<developer>\nfirst\n\nsecond\n</developer>\n\n"},
		{Role: "user", Content: "next"},
		{Role: "user", Content: "<developer>\ntrailing\n</developer>"},
	}
	got := buildOllamaMessages(messages)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("messages = %#v\nwant       %#v", got, want)
	}
}
