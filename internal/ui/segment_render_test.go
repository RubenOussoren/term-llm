package ui

import (
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/tools"
)

func TestRenderSegmentsWithLeadingStateSkipsInvisibleSegments(t *testing.T) {
	const width = 80
	first := scriptHeaderTestSegment("first", tools.CodeExecToolName, "text(1);", ToolSuccess)
	second := scriptHeaderTestSegment("second", tools.CodeWaitToolName, "", ToolSuccess)
	segments := []*Segment{
		{Type: SegmentText, Complete: true, Rendered: "hidden", FlushedRenderedPos: len("hidden")},
		// A resize can shrink the rendered text below the previously flushed offset.
		{Type: SegmentText, Complete: true, Rendered: "short", FlushedRenderedPos: len("a longer line")},
		{Type: SegmentImage, ImagePath: " "},
		first,
		{Type: SegmentText, Complete: true, Rendered: "old\x1b[31mvisible\ntext\x1b[0m", FlushedRenderedPos: 5},
		second,
	}
	var hits []ScriptHeaderHit
	script := &ScriptRenderOptions{Width: width, Expanded: map[string]bool{"second": true}, Hits: &hits}

	// The leading tool is synthetic; the caller supplies its saved plan status.
	got := renderSegmentsWithLeadingState(&Segment{Type: SegmentTool}, true, segments, width, -1, nil, true, false, nil, script)
	firstTool := RenderToolSegment(first, -1, width, false)
	secondTool := RenderToolSegment(second, -1, width, true)
	want := "\n\n" + firstTool + "\n\nvisible\ntext\x1b[0m\n\n" + secondTool
	if got != want {
		t.Fatalf("rendered = %q, want %q", got, want)
	}
	if len(hits) != 2 || hits[0].ToolCallID != "first" || hits[0].Line != 2 || hits[0].Expanded ||
		hits[1].ToolCallID != "second" || hits[1].Line != 7+strings.Count(firstTool, "\n") || !hits[1].Expanded {
		t.Fatalf("unexpected script hits: %#v", hits)
	}
}

func TestRenderSegmentsWithLeadingStateOrdersSubagentDetails(t *testing.T) {
	const width = 80
	seg := &Segment{
		Type:                    SegmentTool,
		ToolName:                "spawn_agent",
		ToolStatus:              ToolSuccess,
		SubagentPrompt:          "review files",
		SubagentPreview:         []string{"recent activity"},
		SubagentExpandedPreview: []string{}, // Non-nil empty overrides the collapsed preview.
		SubagentDiffs: []SubagentDiff{
			{Path: "unchanged.txt", Old: "same", New: "same", Rendered: "stale", Width: width - 1},
			{Path: "cached.txt", Rendered: "cached diff", Width: width},
			{Path: "changed.txt", Old: "old\n", New: "new\n", Rendered: "stale", Width: width - 1},
		},
	}
	diff := RenderDiffSegmentWithOperation("changed.txt", "old\n", "new\n", width, 0, "")
	for _, expanded := range []bool{false, true} {
		got := RenderSegments([]*Segment{seg}, width, -1, nil, false, expanded)
		want := RenderToolSegment(seg, -1, width, expanded) + "\n" + subagentPromptPrefix + "review files"
		if !expanded {
			want += "\n" + subagentPromptPrefix + "recent activity"
		}
		// The unchanged diff still contributes a separator before the cached diff.
		want += "\n\ncached diff\n" + diff
		if got != want {
			t.Fatalf("expanded=%v: rendered = %q, want %q", expanded, got, want)
		}
	}
	if unchanged := seg.SubagentDiffs[0]; unchanged.Rendered != "stale" || unchanged.Width != width-1 {
		t.Fatalf("empty diff replaced the cache: %#v", unchanged)
	}
	if changed := seg.SubagentDiffs[2]; changed.Rendered != diff || changed.Width != width {
		t.Fatalf("changed diff did not refresh the cache: %#v", changed)
	}
}
