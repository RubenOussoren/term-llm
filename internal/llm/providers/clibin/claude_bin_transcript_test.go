package clibin

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestClaudeTranscriptReplaysMixedToolTurn(t *testing.T) {
	p := NewClaudeBinProvider("sonnet", nil)
	messages := []core.Message{
		{Role: core.RoleAssistant, Parts: []core.Part{
			{Type: core.PartText, Text: "Let me compare."},
			{Type: core.PartToolCall, ToolCall: &core.ToolCall{ID: "call_1", Name: "inspect"}},
			{Type: core.PartToolCall, ToolCall: &core.ToolCall{ID: "call_2", Name: "mcp__term-llm__compare"}},
		}},
		{Role: core.RoleTool, Parts: []core.Part{{Type: core.PartToolResult, ToolResult: &core.ToolResult{
			ID: "call_1", Name: "inspect", Content: "legacy summary",
			ContentParts: []core.ToolContentPart{
				{Type: core.ToolContentPartText, Text: "before "},
				{Type: core.ToolContentPartImageData, ImagePath: "preview.png"},
				{Type: core.ToolContentPartText, Text: "after"},
			},
		}}}},
		core.ToolResultMessage("call_2", "mcp__term-llm__compare", "same", nil),
	}
	want := []string{
		"Assistant called tool: mcp__term-llm__inspect",
		"Assistant called tool: mcp__term-llm__compare",
		"Assistant: Let me compare.",
		"Tool result (mcp__term-llm__inspect): before after",
		"Tool result (mcp__term-llm__compare): same",
	}
	if got := p.renderConversationParts(messages); !slices.Equal(got, want) {
		t.Fatalf("replayed transcript = %q, want %q", got, want)
	}
}

func TestClaudePermissionDenialWithoutToolName(t *testing.T) {
	for _, tc := range []struct{ result, want string }{
		{"  Managed policy blocked the call  ", "Managed policy blocked the call"},
		{"", "Claude Code denied a tool call before term-llm could execute it."},
	} {
		p := NewClaudeBinProvider("sonnet", nil)
		ctx := t.Context()
		events := make(chan core.Event, 4)
		var usage *core.Usage
		var sawText, handled bool
		fallback := "partial assistant response"
		line := fmt.Sprintf(`{"type":"result","is_error":true,"permission_denials":[{}],"result":%q}`, tc.result)
		must.NoErr(t, p.handleClaudeLine(ctx, line, false, eventSender{ctx: ctx, ch: events}, &usage, &sawText, &fallback, &handled, nil, false))
		close(events)
		if got := <-events; !handled || !sawText || got.Type != core.EventTextDelta || got.Text != tc.want {
			t.Fatalf("result %q: handled=%v sawText=%v event=%+v, want denial %q", tc.result, handled, sawText, got, tc.want)
		}
	}
}

func TestClaudeResultPublishesContextBeforeTerminalHandling(t *testing.T) {
	for _, subtype := range []string{"error_max_turns", "error_during_execution"} {
		t.Run(subtype, func(t *testing.T) {
			p := NewClaudeBinProvider("sonnet", nil)
			ctx := context.Background()
			events := make(chan core.Event, 8)
			var usage *core.Usage
			var sawText, handled bool
			var fallback string
			consume := func(line string) error {
				return p.handleClaudeLine(ctx, line, false, eventSender{ctx: ctx, ch: events}, &usage, &sawText, &fallback, &handled, nil, false)
			}

			must.NoErr(t, consume(`{"type":"assistant","message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":11},"content":[{"type":"text","text":"Partial answer"}]}}`))
			err := consume(fmt.Sprintf(`{"type":"result","subtype":%q,"is_error":true,"result":"Execution stopped","usage":{"output_tokens":7},"modelUsage":{"claude-sonnet-4-6":{"contextWindow":200000}}}`, subtype))
			close(events)
			var got []core.Event
			for event := range events {
				got = append(got, event)
			}
			wantContext := core.ContextUsage{UsedTokens: 11, Window: 200000}
			if len(got) < 2 || got[0].Type != core.EventContextUsage || got[1].Type != core.EventContextUsage ||
				got[1].Context == nil || *got[1].Context != wantContext {
				t.Fatalf("events = %+v, want the final context reading immediately after the initial one", got)
			}
			if subtype == "error_during_execution" {
				if err == nil || !strings.Contains(err.Error(), "Execution stopped") || handled || usage != nil || len(got) != 2 {
					t.Fatalf("unexpected result for unrequested execution stop: err=%v, handled=%v, usage=%+v, events=%+v", err, handled, usage, got)
				}
				return
			}
			must.NoErr(t, err)
			if !handled || usage == nil || usage.OutputTokens != 7 {
				t.Fatalf("max-turns result not completed: handled=%v, usage=%+v", handled, usage)
			}
			if len(got) != 4 || got[2].Type != core.EventPhase || !strings.Contains(got[2].Text, "out of turns") ||
				got[3].Type != core.EventTextDelta || got[3].Text != "Partial answer" {
				t.Fatalf("events = %+v, want a turn-budget warning followed by the buffered answer", got)
			}
		})
	}
}
