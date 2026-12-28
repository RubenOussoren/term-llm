package export

import (
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
)

func TestExportToMarkdown_ToolPairingAcrossTurnBoundaries(t *testing.T) {
	call := func(id, name string) core.Part {
		return core.Part{Type: core.PartToolCall, ToolCall: &core.ToolCall{ID: id, Name: name}}
	}
	messages := []session.Message{
		{Role: core.RoleAssistant, Parts: []core.Part{
			call("matched", "first matched call"),
			call("orphan", "first orphan call"),
			call("matched", "last matched call"),
			call("orphan", "last orphan call"),
		}},
		{Role: core.RoleSystem, TextContent: "system instructions"},
		{Role: core.RoleTool, Parts: []core.Part{
			{Type: core.PartToolResult, ToolResult: &core.ToolResult{ID: "matched", Name: "tool"}},
			{Type: core.PartToolResult, ToolResult: &core.ToolResult{ID: "matched", Name: "repeated tool"}},
		}},
		{Role: core.RoleUser, TextContent: "next turn"},
		{Role: core.RoleAssistant},
	}
	for _, tc := range []struct {
		name          string
		includeSystem bool
		want          []string
	}{
		{"hidden system keeps the assistant turn open", false, []string{
			"### Assistant", "<summary>last matched call</summary>", "<summary>repeated tool (result)</summary>",
			"<summary>first orphan call</summary>", "---", "### User", "---", "### Assistant", "---",
		}},
		{"visible system closes the assistant turn", true, []string{
			"### Assistant", "<summary>first matched call</summary>", "<summary>first orphan call</summary>",
			"---", "### System", "---", "<summary>tool (result)</summary>", "<summary>repeated tool (result)</summary>",
			"### User", "---", "### Assistant", "---",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			markdown := ToMarkdown(&session.Session{ID: "s"}, messages, Options{ResponseOnly: true, IncludeSystem: tc.includeSystem})
			var got []string
			for _, line := range strings.Split(markdown, "\n") {
				if strings.HasPrefix(line, "### ") || strings.HasPrefix(line, "<summary>") || line == "---" {
					got = append(got, line)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("transcript order:\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
