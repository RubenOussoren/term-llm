package uv

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestRelativeCursorMoveSequencePriority(t *testing.T) {
	tests := []struct {
		name                  string
		from, to              Position
		flags                 tFlag
		caps                  capabilities
		useTabs, useBackspace bool
		want                  string
	}{
		{
			name: "inline newline resets the horizontal origin",
			from: Pos(4, 0), to: Pos(1, 5), flags: tMapNewline,
			want: strings.Repeat("\n", 5) + ansi.CursorForward(1),
		},
		{
			name: "fullscreen newline loses a tie and does not reset the column",
			from: Pos(4, 0), to: Pos(4, 4), flags: tFullscreen | tMapNewline,
			want: ansi.CursorDown(4),
		},
		{
			name: "vertical absolute wins a tie",
			from: Pos(4, 0), to: Pos(4, 5), flags: tFullscreen, caps: capVPA,
			want: ansi.VerticalPositionAbsolute(6),
		},
		{
			name: "reverse index when the target is not the top row",
			from: Pos(0, 2), to: Pos(0, 1), flags: tRelativeCursor,
			want: ansi.ReverseIndex,
		},
		{
			name: "cursor up to the top row",
			from: Pos(0, 1), to: Pos(0, 0), flags: tRelativeCursor,
			want: ansi.CursorUp(1),
		},
		{
			name: "horizontal absolute wins a tie and prefers HPA to CHA",
			from: Pos(6, 0), to: Pos(8, 0), caps: capHPA | capCHA,
			want: ansi.HorizontalPositionAbsolute(9),
		},
		{
			name: "relative mode suppresses horizontal absolute",
			from: Pos(6, 0), to: Pos(8, 0), flags: tRelativeCursor, caps: capHPA | capCHA,
			want: ansi.CursorForward(2),
		},
		{
			name: "forward tabs use literal tabs even when CHT is shorter",
			from: Pos(0, 0), to: Pos(65, 0), caps: capCHT, useTabs: true,
			want: strings.Repeat("\t", 8) + ansi.CursorForward(1),
		},
		{
			name: "forward tabs count the final stationary tab at the right edge",
			from: Pos(64, 0), to: Pos(79, 0), useTabs: true,
			want: "\t\t\t" + ansi.CursorForward(0),
		},
		{
			name: "backward tabs and backspace use the remaining distance",
			from: Pos(16, 0), to: Pos(7, 0), caps: capCBT, useTabs: true, useBackspace: true,
			want: ansi.CursorBackwardTab(1) + "\b",
		},
		{
			name: "backward tabs stop once they reach the left edge",
			from: Pos(16, 0), to: Pos(0, 0), caps: capCBT, useTabs: true, useBackspace: true,
			want: ansi.CursorBackwardTab(2),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &TerminalRenderer{tabs: DefaultTabStops(80), flags: tt.flags, caps: tt.caps}
			got := relativeCursorMove(s, nil, tt.from.X, tt.from.Y, tt.to.X, tt.to.Y, true, tt.useTabs, tt.useBackspace)
			if got != tt.want {
				t.Errorf("relativeCursorMove() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRelativeCursorMoveOverwriteChoice(t *testing.T) {
	tests := []struct {
		name string
		cell Cell
		row  int
		want string
	}{
		{name: "matching cell after tab", cell: Cell{Content: "x", Width: 1}, want: "\tx"},
		{name: "different style", cell: Cell{Content: "x", Width: 1, Style: Style{Attrs: AttrBold}}, want: "\t" + ansi.CursorForward(1)},
		{name: "different link", cell: Cell{Content: "x", Width: 1, Link: Link{URL: "https://example.com"}}, want: "\t" + ansi.CursorForward(1)},
		{name: "overwrite loses byte cost ties", cell: Cell{Content: "€", Width: 1}, want: "\t" + ansi.CursorForward(1)},
		{name: "negative row has no cells to overwrite", row: -1, want: "\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf := NewRenderBuffer(16, 1)
			// A mismatched style before the first tab stop must not rule out overwriting.
			buf.SetCell(0, 0, &Cell{Content: "y", Width: 1, Style: Style{Attrs: AttrBold}})
			buf.SetCell(8, 0, &tt.cell)
			s := &TerminalRenderer{tabs: DefaultTabStops(16)}
			if got := relativeCursorMove(s, buf, 0, tt.row, 9, tt.row, true, true, false); got != tt.want {
				t.Errorf("relativeCursorMove() = %q, want %q", got, tt.want)
			}
		})
	}
}
