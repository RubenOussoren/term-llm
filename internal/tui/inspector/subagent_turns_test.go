package inspector

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/ui"
)

type subagentTranscriptStore struct {
	session.NoopStore
	messages []session.Message
}

func (s *subagentTranscriptStore) GetMessages(_ context.Context, id string, limit, offset int) ([]session.Message, error) {
	if id != "child" || limit != 0 || offset != 0 {
		return nil, session.ErrNotFound
	}
	return s.messages, nil
}

func TestInspectorSubagentTurns(t *testing.T) {
	word := strings.Repeat("a", 28)
	result := strings.Repeat("x", 200)
	store := &subagentTranscriptStore{messages: []session.Message{
		{Role: core.RoleUser, Parts: []core.Part{
			{Type: core.PartStallGuardNudge},
			{Type: core.PartText, Text: strings.Repeat("preface\n", 39) + word + " " + word + "\ntail"},
		}},
		{Role: core.RoleTool, Parts: []core.Part{
			{Type: core.PartText, Text: "note"},
			{Type: core.PartImage, ImageData: &core.ToolImageData{MediaType: "image/png"}},
			inspectorCall("call", "command"),
			{Type: core.PartText, Text: "\n"},
			{Type: core.PartToolResult, ToolResult: &core.ToolResult{Name: "shell", IsError: true, Content: result + "hidden"}},
		}},
		{Role: core.RoleEvent, Parts: []core.Part{{Type: core.PartImage}}},
	}}
	const firstID = "subagent-child-msg-0"
	for _, tt := range []struct {
		name, lastLines string
		expanded        bool
		firstEnd        int
	}{
		{"collapsed", "  │   ... (2 more lines, press 'e' to expand)\n", false, 51},
		{"expanded", "  │   " + word + "\n  │   tail\n", true, 52},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := NewContentRenderer(50, ui.DefaultStyles(), map[string]bool{firstID: tt.expanded}, store, "", "", nil, config.ReasoningConfig{})
			content, items := r.renderSubagentSession("child", 7)
			want := "\n  ┌─ Subagent Internal Turns ─────\n  │ ─── Harness notice ───\n" +
				strings.Repeat("  │   preface\n", 39) + "  │   " + word + "\n" + tt.lastLines +
				"  │ ─── Tool ───\n  │   note[Image: image/png][Tool Call: shell]\n  │   [Tool Result: shell ✗]\n  │   " + result + "...\n" +
				"  │ ─── event ───\n  │   (empty)\n  └───────────────────────"
			if got := ui.StripANSI(content); got != want {
				t.Fatalf("subagent rendering:\n%s\nwant:\n%s", got, want)
			}
			wantItems := []ContentItem{
				{ID: firstID, ItemType: "subagent_message", StartLine: 10, EndLine: tt.firstEnd, IsTruncated: !tt.expanded, TotalLines: 42},
				{ID: "subagent-child-msg-1", ItemType: "subagent_message", StartLine: tt.firstEnd + 1, EndLine: tt.firstEnd + 4, TotalLines: 3},
				{ID: "subagent-child-msg-2", ItemType: "subagent_message", StartLine: tt.firstEnd + 5, EndLine: tt.firstEnd + 6, TotalLines: 1},
			}
			if !slices.Equal(items, wantItems) {
				t.Fatalf("items = %+v, want %+v", items, wantItems)
			}
		})
	}
}
