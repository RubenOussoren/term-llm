package uv

import "github.com/charmbracelet/x/ansi"

// firstChangedCell finds the first cell that still needs painting after any
// profitable leading erase. That erase also updates the retained row.
func (s *TerminalRenderer) firstChangedCell(newbuf *RenderBuffer, oldLine, newLine Line, y int) int {
	width := newbuf.Width()
	blank := newLine.At(0)
	if !canClearWith(blank) {
		first := 0
		for first < width && cellEqual(newLine.At(first), oldLine.At(first)) {
			first++
		}
		return first
	}

	oldFirst := leadingBlankCells(oldLine, blank, s.curbuf.Width())
	newFirst := leadingBlankCells(newLine, blank, width)
	if oldFirst == newFirst {
		for newFirst < width && cellEqual(oldLine.At(newFirst), newLine.At(newFirst)) {
			newFirst++
		}
		return newFirst
	}
	if newFirst-oldFirst <= len(ansi.EraseLineLeft) {
		return min(oldFirst, newFirst)
	}

	x, erase := newFirst-1, ansi.EraseLineLeft
	if newFirst == width {
		x, erase = 0, ansi.EraseLineRight
	}
	s.move(newbuf, x, y)
	s.updatePen(blank)
	_, _ = s.buf.WriteString(erase)
	for x := oldFirst; x < newFirst; x++ {
		oldLine.Set(x, blank)
	}
	return newFirst
}

func leadingBlankCells(line Line, blank *Cell, width int) int {
	x := 0
	for x < width && cellEqual(line.At(x), blank) {
		x++
	}
	return x
}

// paintNarrowLine emits the changed range after the leading erase, if any.
func (s *TerminalRenderer) paintNarrowLine(newbuf *RenderBuffer, oldLine, newLine Line, y, first int) {
	// Use the new width for both rows, even while resizing.
	last := newbuf.Width() - 1
	blank := newLine.At(last)
	if !canClearWith(blank) {
		// Without an erasable margin, trim only cells shared by both rows.
		for last > first && cellEqual(newLine.At(last), oldLine.At(last)) {
			last--
		}
		s.move(newbuf, first, y)
		s.putRange(newbuf, oldLine, newLine, y, first, last)
		return
	}

	oldLast := lastBeforeTrailingBlanks(oldLine, blank, first, last)
	newLast := lastBeforeTrailingBlanks(newLine, blank, first, last)
	extra := oldLast - newLast
	el0Cost := s.el0Cost()
	if newLast == first && extra > el0Cost {
		s.move(newbuf, first, y)
		if !cellEqual(newLine.At(first), blank) {
			s.putCell(newbuf, newLine.At(first))
		}
		s.clearToEnd(newbuf, blank, false)
		return
	}
	if oldLast == newLast || cellEqual(newLine.At(newLast), oldLine.At(oldLast)) {
		s.paintLineBeforeSuffix(newbuf, oldLine, newLine, blank, y, first, oldLast, newLast)
		return
	}

	s.move(newbuf, first, y)
	if extra > el0Cost {
		s.putRangeAndClearLine(newbuf, oldLine, newLine, blank, y, first, newLast)
		return
	}
	s.putRange(newbuf, oldLine, newLine, y, first, max(oldLast, newLast))
}

func lastBeforeTrailingBlanks(line Line, blank *Cell, first, last int) int {
	for last > first && cellEqual(line.At(last), blank) {
		last--
	}
	return last
}

// paintLineBeforeSuffix preserves the matching tail when shifting it is cheaper
// than painting over it. The wide-row fallback has already excluded wide leaders.
func (s *TerminalRenderer) paintLineBeforeSuffix(newbuf *RenderBuffer, oldLine, newLine Line, blank *Cell, y, first, oldLast, newLast int) {
	newEnd := newLast
	end := max(oldLast, newLast)
	// Keep one matching pair at the edge of the painted range. Either index
	// may reach -1 when a resize leaves one row shorter than the other.
	for oldLast >= 0 && newLast >= 0 &&
		cellEqual(newLine.At(newLast), oldLine.At(oldLast)) &&
		cellEqual(newLine.At(newLast-1), oldLine.At(oldLast-1)) {
		oldLast--
		newLast--
	}
	last := min(oldLast, newLast)
	if last >= first {
		s.move(newbuf, first, y)
		s.putRange(newbuf, oldLine, newLine, y, first, last)
	}
	if oldLast == newLast {
		return
	}
	if oldLast < newLast {
		// Zero cells can remain in the row even without a wide leader.
		for last > 0 {
			next := newLine.At(last + 1)
			if next == nil || !next.IsZero() {
				break
			}
			last--
			oldLast--
		}
		s.move(newbuf, last+1, y)
		// Preserve the renderer's established choice: repaint on ICH-capable
		// terminals; otherwise insertCells uses insert/replace mode (IRM).
		if s.caps.Contains(capICH) {
			s.putRange(newbuf, oldLine, newLine, y, last+1, end)
		} else {
			s.insertCells(newbuf, newLine[last+1:], newLast-oldLast)
		}
		return
	}

	s.move(newbuf, last+1, y)
	count := oldLast - newLast
	if 3+count > len(ansi.EraseLineRight)+newEnd-(last+1) {
		s.putRangeAndClearLine(newbuf, oldLine, newLine, blank, y, last+1, newEnd)
		return
	}
	s.updatePen(blank)
	s.deleteCells(count)
}

// putRangeAndClearLine reanchors the cursor if putRange did not advance it to
// the end (for example, when it used an erase or skipped an unchanged tail).
func (s *TerminalRenderer) putRangeAndClearLine(newbuf *RenderBuffer, oldLine, newLine Line, blank *Cell, y, first, last int) {
	if s.putRange(newbuf, oldLine, newLine, y, first, last) {
		s.move(newbuf, last+1, y)
	}
	s.clearToEnd(newbuf, blank, false)
}
