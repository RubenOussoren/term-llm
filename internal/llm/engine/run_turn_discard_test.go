package engine

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestProviderTurnDiscardClearsAccumulatedOutput(t *testing.T) {
	provider := &reasoningInlineProvider{ordered: true, events: []core.Event{
		reasoningEvent("discarded thought"),
		{Type: core.EventTextDelta, Text: "discarded text"},
		{Type: core.EventProviderReplay, ProviderReplay: &core.ProviderReplayItem{Raw: json.RawMessage(`{"type":"reasoning","id":"discarded"}`)}},
		{Type: core.EventUsage, Use: &core.Usage{InputTokens: 100}},
		{Type: core.EventAttemptDiscard},
		{Type: core.EventTextDelta}, // Empty deltas are forwarded as-is, not tagged as attempt output.
		reasoningEvent("kept thought"),
		{Type: core.EventTextDelta, Text: "kept text"},
		{Type: core.EventUsage, Use: &core.Usage{InputTokens: 7}},
	}}
	registry := NewToolRegistry()
	registry.Register(&mockTool{name: "test_tool"})
	engine := NewEngine(provider, registry)
	var completed []core.Message
	var metrics core.TurnMetrics
	engine.SetTurnCompletedCallback(func(_ context.Context, _ int, messages []core.Message, usage core.TurnMetrics) error {
		completed = append(completed, messages...)
		metrics = usage
		return nil
	})
	stream, err := engine.Stream(context.Background(), core.Request{
		Messages: []core.Message{core.UserText("answer")}, Tools: []core.ToolSpec{{Name: "test_tool"}},
	})
	must.NoErr(t, err)
	defer stream.Close()

	var discardCount int
	var emptyDeltaSeen bool
	for {
		event, err := stream.Recv()
		if err == io.EOF {
			break
		}
		must.NoErr(t, err)
		must.NoErr(t, event.Err)
		switch event.Type {
		case core.EventAttemptDiscard:
			discardCount++
			if !event.ProviderTurnIndexSet || event.ProviderTurnIndex != 0 {
				t.Fatalf("discard missing first-turn identity: %#v", event)
			}
		case core.EventTextDelta:
			if event.Text == "" {
				emptyDeltaSeen = true
				if event.ProviderTurnIndexSet || discardCount != 1 {
					t.Fatalf("empty delta was tagged or did not follow discard: %#v", event)
				}
			}
		case core.EventProviderReplay:
			t.Fatal("internal provider replay escaped the engine")
		}
	}
	if discardCount != 1 || !emptyDeltaSeen {
		t.Fatalf("discard events = %d, saw empty delta = %t", discardCount, emptyDeltaSeen)
	}
	if len(completed) != 1 || metrics.InputTokens != 7 {
		t.Fatalf("completed = %#v, metrics = %#v", completed, metrics)
	}
	if got, want := displayedInlineParts(completed[0]), []string{"thought:kept thought", "text:kept text"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted output = %v, want %v", got, want)
	}
	for _, part := range completed[0].Parts {
		if part.ProviderReplay != nil {
			t.Fatalf("persisted discarded replay: %#v", part.ProviderReplay)
		}
	}
}
