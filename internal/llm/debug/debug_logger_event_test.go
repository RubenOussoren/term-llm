package debug

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	. "github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestDebugLogger_LogEventTruncationAndFlush(t *testing.T) {
	dir := t.TempDir()
	logger, err := NewLogger(dir, "events")
	must.NoErr(t, err)
	defer logger.Close()

	prefix := strings.Repeat("x", 500)
	long := prefix + "more"
	truncated := prefix + "...[truncated]"
	events := []struct {
		event Event
		data  map[string]any
	}{
		{Event{Type: EventReasoningDelta, Text: long, ReasoningKind: ReasoningKindSummary},
			map[string]any{"reasoning_kind": "summary", "text": truncated, "text_len": float64(len(long))}},
		{Event{Type: EventToolExecStart, ToolCallID: "call", ToolName: "shell", ToolOutput: long},
			map[string]any{"tool_call_id": "call", "tool_name": "shell"}},
		{Event{Type: EventToolExecEnd, ToolCallID: "call", ToolName: "shell", ToolOutput: long},
			map[string]any{"tool_call_id": "call", "tool_name": "shell", "success": false, "output": truncated}},
		{Event{Type: EventDone}, nil},
	}
	for _, tc := range events {
		logger.LogEvent(tc.event)
	}

	// Read before Close to verify EventDone flushes the preceding entries.
	raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	must.NoErr(t, err)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for _, tc := range events {
		var logged struct {
			Type EventType      `json:"event_type"`
			Data map[string]any `json:"data"`
		}
		must.NoErr(t, decoder.Decode(&logged))
		if logged.Type != tc.event.Type || !reflect.DeepEqual(logged.Data, tc.data) {
			t.Errorf("logged %s data %+v; want %s data %+v", logged.Type, logged.Data, tc.event.Type, tc.data)
		}
	}
}
