package ask

import (
	"encoding/json"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestAskProgressiveBridgeDeduplicatesToolLifecycle(t *testing.T) {
	bridge := NewProgressiveBridge(16)
	args := json.RawMessage(`{"path":"test.go"}`)
	end := core.Event{
		Type: core.EventToolExecEnd, ToolCallID: "call-1", ToolName: "read_file", ToolSuccess: true,
		ToolImages: []string{"image.png"},
		ToolMedia:  []core.MediaArtifact{{SourcePath: "clip.mp4"}},
		ToolDiffs:  []core.DiffData{{File: "test.go", Operation: "create"}},
	}
	for _, ev := range []core.Event{
		{Type: core.EventToolExecStart, ToolCallID: "call-1", ToolName: " update_progress "},
		{Type: core.EventToolCall, Tool: &core.ToolCall{ID: "call-1", Name: "read_file", Arguments: args}},
		{Type: core.EventToolExecStart, ToolCallID: "call-1", ToolName: "read_file"},
		end, end,
	} {
		must.NoErr(t, bridge.HandleEvent(ev))
	}
	bridge.CloseSuccess()

	want := []ui.StreamEventType{ui.StreamEventToolStart, ui.StreamEventToolEnd, ui.StreamEventImage, ui.StreamEventMedia, ui.StreamEventDiff, ui.StreamEventDone}
	for i, kind := range want {
		got, ok := <-bridge.Events()
		if !ok || got.Type != kind {
			t.Fatalf("event %d = %+v (open=%v), want type %v", i, got, ok, kind)
		}
		if i == 0 && (got.ToolCallID != "call-1" || got.ToolName != "read_file" || string(got.ToolArgs) != string(args)) {
			t.Errorf("tool start lost announced call fields: %+v", got)
		}
	}
	if _, ok := <-bridge.Events(); ok {
		t.Error("unexpected events after done")
	}
	if got := bridge.Stats().ToolCallCount; got != 1 {
		t.Errorf("tool count = %d, want 1", got)
	}
}
