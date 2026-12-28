package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
)

func TestStreamAdapterCompletionUsesLatestUsageAtEOF(t *testing.T) {
	first := core.Usage{OutputTokens: 9}
	last := core.Usage{OutputTokens: 4}
	stream := &testStream{events: []core.Event{
		{Type: core.EventUsage, Use: &first},
		{Type: core.EventDone},
		{Type: core.EventError}, // An error event without an error is ignored.
		{Type: core.EventTextDelta, Text: "next turn"},
		{Type: core.EventUsage, Use: &last},
		{Type: core.EventUsage}, // Nil usage must not overwrite the output count.
	}}
	adapter := NewStreamAdapter(10)
	adapter.ProcessStream(nil, stream)
	assertProcessStreamEvents(t, adapter.Events(), []StreamEvent{
		UsageEvent(first), TextEvent("next turn"), UsageEvent(last), DoneEvent(last.OutputTokens),
	})
}

type processStreamRecvFunc func() (core.Event, error)

func (f processStreamRecvFunc) Recv() (core.Event, error) { return f() }
func (processStreamRecvFunc) Close() error                { return nil }

func TestStreamAdapterStopsOnTerminalError(t *testing.T) {
	fault := errors.New("stream failed")
	wrappedEOF := fmt.Errorf("transport: %w", io.EOF)
	for _, tc := range []struct {
		name   string
		event  core.Event
		err    error
		cancel bool
		want   []StreamEvent
	}{
		{name: "provider error", event: core.Event{Type: core.EventError, Err: fault}, want: []StreamEvent{ErrorEvent(fault)}},
		{name: "receive error takes precedence", event: core.Event{Type: core.EventTextDelta, Text: "not delivered"}, err: wrappedEOF, want: []StreamEvent{ErrorEvent(wrappedEOF)}},
		{name: "cancelled receive", err: fault, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			adapter := NewStreamAdapter(4)
			calls := 0
			adapter.ProcessStream(ctx, processStreamRecvFunc(func() (core.Event, error) {
				calls++
				if calls > 1 {
					return core.Event{}, io.EOF
				}
				if tc.cancel {
					cancel()
				}
				return tc.event, tc.err
			}))
			if calls != 1 {
				t.Errorf("Recv called %d times, want 1", calls)
			}
			assertProcessStreamEvents(t, adapter.Events(), tc.want)
		})
	}
}

func TestStreamAdapterDiscoveryCommitsUsageAndDedupesExec(t *testing.T) {
	committed := core.Usage{InputTokens: 5, OutputTokens: 3}
	discarded := core.Usage{InputTokens: 12, OutputTokens: 8}
	call := &core.ToolDiscoveryCall{ID: "search-1", Arguments: []byte(`{"query":"edit"}`)}
	output := &core.ToolDiscoveryOutput{
		CallID: call.ID, CatalogueGen: 2, CatalogueHash: "catalogue",
		Tools: []core.DiscoveredTool{{Spec: core.ToolSpec{Name: "edit_file"}}},
	}
	stream := &testStream{events: []core.Event{
		{Type: core.EventUsage, Use: &committed},
		{Type: core.EventDiscoveryCall, DiscoveryCall: call},
		{Type: core.EventAttemptDiscard},
		{Type: core.EventToolExecStart, ToolCallID: call.ID, ToolName: "tool_search"},
		{Type: core.EventDiscoveryOutput, DiscoveryOutput: output},
		{Type: core.EventToolExecEnd, ToolCallID: call.ID, ToolName: "tool_search"},
		{Type: core.EventUsage, Use: &discarded},
		{Type: core.EventAttemptDiscard},
	}}
	adapter := NewStreamAdapter(12)
	adapter.ProcessStream(context.Background(), stream)
	assertProcessStreamEvents(t, adapter.Events(), []StreamEvent{
		UsageEvent(committed),
		ToolStartEvent(call.ID, "tool_search", "(native client discovery)", call.Arguments),
		AttemptDiscardEvent(),
		ToolEndEvent(call.ID, "tool_search", `{"catalogue_generation":2,"catalogue_hash":"catalogue","execution":"client","tools":["edit_file"]}`, true),
		UsageEvent(discarded),
		AttemptDiscardEvent(),
		DoneEvent(discarded.OutputTokens),
	})
	stats := adapter.Stats()
	if stats.InputTokens != committed.InputTokens || stats.OutputTokens != committed.OutputTokens || stats.LLMCallCount != 1 || stats.ToolCallCount != 1 {
		t.Fatalf("stats = %d input, %d output, %d LLM calls, %d tool calls; want only committed usage and discovery", stats.InputTokens, stats.OutputTokens, stats.LLMCallCount, stats.ToolCallCount)
	}
}

func assertProcessStreamEvents(t *testing.T, events <-chan StreamEvent, want []StreamEvent) {
	t.Helper()
	var got []StreamEvent
	for event := range events {
		got = append(got, event)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
}
