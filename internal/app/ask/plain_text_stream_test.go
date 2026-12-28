package ask

import (
	"testing"

	"github.com/term-llm/term-llm/internal/ui"
)

func TestStreamPlainText_CommitAtTermination(t *testing.T) {
	for _, tt := range []struct {
		name   string
		events []ui.StreamEvent
		want   string
	}{
		{
			name:   "done commits buffered text",
			events: []ui.StreamEvent{ui.TextEvent("buffered"), ui.DoneEvent(0)},
			want:   "buffered\n\n",
		},
		{
			name:   "bare close drops buffered text",
			events: []ui.StreamEvent{ui.TextEvent("buffered")},
			want:   "\n",
		},
		{
			name: "close drains pending tools after buffered text",
			events: []ui.StreamEvent{
				ui.ToolStartEvent("a", "shell", "(pending)", nil),
				ui.TextEvent("buffered"),
			},
			want: "buffered\n\n" + ui.ErrorCircle() + " shell(pending)\n\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := captureStreamPlainTextOutput(t, tt.events, false); got != tt.want {
				t.Fatalf("stdout = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStreamPlainText_ToolBatchWaitsForAllEntries(t *testing.T) {
	got := captureStreamPlainTextOutput(t, []ui.StreamEvent{
		ui.ToolStartEvent("a", "shell", "(first)", nil),
		ui.ToolStartEvent("b", "shell", "(second)", nil),
		ui.ToolStartEvent("b", "shell", "(duplicate)", nil),
		ui.ToolEndEvent("b", "shell", "(second)", true),
		ui.ToolEndEvent("b", "shell", "(duplicate)", false),
		ui.ToolEndEvent("unmatched", "shell", "(unmatched)", true),
		ui.TextEvent("before batch"),
		ui.ToolEndEvent("a", "shell", "(first)", false),
		ui.TextEvent("after batch"),
		ui.DoneEvent(0),
	}, false)
	want := "before batch\n\n" + ui.ErrorCircle() + " shell(first)\n" +
		ui.SuccessCircle() + " shell(second)\n\nafter batch\n\n"
	if got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestStreamPlainText_MatchesAnonymousToolCompletionsInStartOrder(t *testing.T) {
	got := captureStreamPlainTextOutput(t, []ui.StreamEvent{
		ui.ToolStartEvent("", "shell", "(first)", nil),
		ui.ToolStartEvent("", "shell", "(second)", nil),
		ui.ToolEndEvent("", "shell", "", true),
		ui.TextEvent("before batch"),
		ui.ToolEndEvent("", "shell", "", false),
		ui.DoneEvent(0),
	}, false)
	want := "before batch\n\n" + ui.SuccessCircle() + " shell(first)\n" +
		ui.ErrorCircle() + " shell(second)\n\n"
	if got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}
