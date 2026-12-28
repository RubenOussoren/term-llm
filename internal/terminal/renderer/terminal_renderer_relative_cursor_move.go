package uv

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Vertical movement can change the horizontal origin when newline mapping
// turns a line feed into a carriage return as well.
func verticalCursorMove(s *TerminalRenderer, from, to int) (seq string, resetColumn bool) {
	if to == from {
		return "", false
	}
	if to < from && from-to == 1 && from-1 > 0 {
		// TODO: Ensure we're not unintentionally scrolling the screen up.
		return ansi.ReverseIndex, false
	}
	if s.caps.Contains(capVPA) && !s.flags.Contains(tRelativeCursor) {
		seq = ansi.VerticalPositionAbsolute(to + 1)
	}
	if to < from {
		return shorterCursorSequence(seq, ansi.CursorUp(from-to)), false
	}
	n := to - from
	seq = shorterCursorSequence(seq, ansi.CursorDown(n))
	if !s.flags.Contains(tFullscreen) || n < len(seq) {
		return strings.Repeat("\n", n), s.flags.Contains(tMapNewline)
	}
	return seq, false
}

// Prefer the absolute move on ties, unless it is unavailable (empty).
func shorterCursorSequence(preferred, relative string) string {
	if preferred == "" || len(relative) < len(preferred) {
		return relative
	}
	return preferred
}

func horizontalCursorTabs(s *TerminalRenderer, col, target int) (seq string, landing int) {
	tabs, count := s.tabs, 0
	if col < target {
		for next := tabs.Next(col); next <= target; next = tabs.Next(col) {
			count++
			// At the right edge the next tab is stationary. Count it once.
			if next == col {
				break
			}
			col = next
		}
		// Use literal tabs: not all terminals support CHT.
		return strings.Repeat("\t", count), col
	}

	if !s.caps.Contains(capCBT) {
		return "", col // VT100 does not support backward tabs.
	}
	for prev := tabs.Prev(col); prev >= target; prev = tabs.Prev(col) {
		count++
		col = prev
		if col <= 0 {
			break
		}
	}
	if count == 0 {
		return "", col
	}
	return ansi.CursorBackwardTab(count), col
}

func overwriteCursorMove(s *TerminalRenderer, buf *RenderBuffer, x, y, n int, fallback string) string {
	if y < 0 {
		return "" // A negative row has no cells to rewrite.
	}
	// Verify the whole path before building the candidate, skipping missing
	// cells and wide-glyph placeholders. A real cell advances by its width.
	for i := 0; i < n; i++ {
		cell := buf.CellAt(x+i, y)
		if cell == nil || cell.Width <= 0 {
			continue
		}
		i += cell.Width - 1
		if !cell.Style.Equal(&s.cur.Style) || !cell.Link.Equal(&s.cur.Link) {
			return fallback
		}
	}

	var text string
	for i := 0; i < n; i++ {
		cell := buf.CellAt(x+i, y)
		if cell == nil || cell.Width <= 0 {
			continue
		}
		content := cell.String()
		if len(content) >= len(fallback)-len(text) {
			return fallback // Only a strictly shorter overwrite wins.
		}
		text += content
		i += cell.Width - 1
	}
	return text
}
