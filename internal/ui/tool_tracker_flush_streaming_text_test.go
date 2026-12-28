package ui

import "testing"

func TestFlushStreamingTextFallbackRetriesEmptyANSISuffix(t *testing.T) {
	const width = 80
	tracker := NewToolTracker()
	tracker.TextMode = true
	tracker.AddTextSegment("A complete first paragraph.\n\n", width)
	if got := tracker.FlushStreamingText(0, width, func(string, int) string { return "first" }).ToPrint; got != "first" {
		t.Fatalf("initial flush = %q, want first", got)
	}
	tracker.AddTextSegment("A complete second paragraph.\n\n", width)
	seg := &tracker.Segments[0]
	before := seg.FlushedPos

	// The previous rendered offset lands inside the trailing CSI sequence.
	const rewritten = "abcd\x1b[0m"
	if got := tracker.FlushStreamingText(0, width, func(string, int) string { return rewritten }).ToPrint; got != "" {
		t.Fatalf("empty ANSI-safe suffix flushed %q", got)
	}
	if seg.FlushedPos != before || seg.FlushedRenderedPos != len("first") {
		t.Fatalf("empty suffix changed cursors to %d/%d", seg.FlushedPos, seg.FlushedRenderedPos)
	}
	if got := tracker.FlushStreamingText(0, width, func(string, int) string { return rewritten + "second" }).ToPrint; got != "second" {
		t.Fatalf("retry = %q, want second", got)
	}
}
