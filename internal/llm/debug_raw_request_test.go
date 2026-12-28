package llm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/runtimeoutput"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestDebugRawRequestOutput(t *testing.T) {
	call := &core.ToolCall{Name: "lookup", ID: "call-1", Arguments: []byte(`{ "q": "a" }`)}
	req := core.Request{
		Model: "test-model", Search: true, ParallelToolCalls: true,
		ToolChoice:      core.ToolChoice{Mode: core.ToolChoiceName, Name: "lookup"},
		MaxOutputTokens: 64, Temperature: 0.5, TopP: 0.75, ReasoningEffort: "low",
		Tools: []core.ToolSpec{
			{Name: "lookup", Description: "Find an item", Schema: map[string]any{"type": "object"}},
			{Name: "invalid", Schema: map[string]any{"unsupported": func() {}}},
		},
		Messages: []core.Message{
			{Role: core.RoleUser, Parts: []core.Part{
				{Type: core.PartText, Text: "question\n"},
				{Type: core.PartImage, ImageData: &core.ToolImageData{MediaType: "image/png", Base64: "aW1n"}},
				{Type: core.PartFile, Text: "file note", ReasoningKind: " SUMMARY ", ReasoningSummaryTitle: "heading",
					ReasoningContent: "hidden", ReasoningItemID: "reason-1", ReasoningEncryptedContent: "ciphertext"},
			}},
			{Role: core.RoleAssistant, Parts: []core.Part{
				{Type: core.PartToolCall, ToolCall: call},
				{Type: core.PartToolCall}, {Type: core.PartToolResult}, {Type: core.PartImage},
				{Type: core.PartProviderReplay, Text: "ignored", ToolCall: call},
			}},
			{Role: core.RoleTool, Parts: []core.Part{
				{Type: core.PartToolResult, ToolResult: &core.ToolResult{Name: "lookup", ID: "call-1", Content: "line one\nline two"}},
			}},
		},
	}
	const wantBody = `provider: test-provider
credential: test-credential
model: test-model
search: true
parallel_tool_calls: true
tool_choice: name (lookup)
max_output_tokens: 64
temperature: 0.50
top_p: 0.75
reasoning_effort: low
tools:
- name: lookup
  description: Find an item
  schema:
{
    "type": "object"
  }
- name: invalid
  schema:
  (invalid schema)
messages:
[1] role=user
text:
question

[image image/png len=4]
text:
file note
reasoning_kind: summary
reasoning_summary_title: heading
reasoning_content_len: 6
reasoning_item_id: reason-1
reasoning_encrypted_content_len: 10
reasoning_encrypted_content_hash: 305531dcc50ebca3
---
[2] role=assistant
tool_call name=lookup id=call-1
args:
{ "q": "a" }
---
[3] role=tool
tool_result name=lookup id=call-1
result:
line one
line two
---`
	dir := t.TempDir()
	closeLog, err := runtimeoutput.Start(dir)
	must.NoErr(t, err)
	defer closeLog()
	DebugRawRequest(false, "test-provider", "test-credential", req, "Disabled Request")
	DebugRawRequest(true, "test-provider", "test-credential", req, "Raw Request")
	data, err := os.ReadFile(filepath.Join(dir, "tui.log"))
	must.NoErr(t, err)
	got := string(data)
	stamp, _, ok := strings.Cut(strings.TrimPrefix(got, "\n["), "]")
	if !ok {
		t.Fatalf("missing debug timestamp: %q", got)
	}
	_, err = time.Parse(time.RFC3339Nano, stamp)
	must.NoErr(t, err)
	want := "\n[" + stamp + "] Raw Request\n" + wantBody + "\n[" + stamp + "] END Raw Request\n\n"
	if got != want {
		t.Fatalf("debug request output mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}
