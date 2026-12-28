package tea

import (
	"bytes"
	"fmt"
	"image/color"
	"io"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lucasb-eyer/go-colorful"
)

// drawFrameLocked prepares the cell buffer and returns the row history to
// retain if the frame write succeeds. Inline frames don't retain row history.
func (s *cursedRenderer) drawFrameLocked(view *View) (lines []string, independent bool) {
	content := uv.NewStyledString(view.Content)
	frameArea := uv.Rect(0, 0, s.width, s.height)
	if !view.AltScreen {
		frameArea.Max.Y = content.Height()
	} else if view.Content == "" {
		frameArea.Max.Y = 0
	}

	if s.starting && s.hardTabs {
		_, _ = s.scr.WriteString(ansi.SetTabEvery8Columns)
	}
	// The next paint drains any pending erase.
	s.starting = false
	s.pendingErase = false

	if frameArea != s.cellbuf.Bounds() {
		s.scr.Erase()
		s.cellbuf.Touched = nil
		s.cellbuf.Resize(frameArea.Dx(), frameArea.Dy())
		// Previous row indices no longer describe this geometry.
		s.nextContentLines = s.lastContentLines[:0]
		s.lastContentLines = nil
		s.lastContentIndependent = true
	}

	independent = true // A frame without retained rows is vacuously independent.
	incremental := false
	if view.AltScreen {
		lines = splitLinesReuse(s.nextContentLines, view.Content)
		// Both fast paths and the next frame use this same per-row verdict.
		independent = s.contentLinesIndependent(lines)
		if !s.forceRedraw {
			shift, top, bottom := detectContentShift(s.lastContentLines, lines)
			incremental = shift != 0 && s.drawVerticalScroll(lines, independent, shift, top, bottom)
			incremental = incremental || s.drawChangedRows(lines, independent)
		}
	}
	if !incremental {
		// Only exact shifts or bounded, independently styled row changes can
		// bypass full-frame parsing.
		s.cellbuf.Clear()
		content.Draw(s.cellbuf, s.cellbuf.Bounds())
	}
	if height := frameArea.Dy(); height > s.height {
		s.cellbuf.Lines = s.cellbuf.Lines[height-s.height:]
	}
	return lines, independent
}

// updateFrameAppearanceLocked queues color, cursor style and progress changes
// in that order, after mode changes and before the cell diff.
func (s *cursedRenderer) updateFrameAppearanceLocked(view *View) {
	prev := &View{}
	if s.hasLastView {
		prev = &s.lastView
	}
	var cursorColor, prevCursorColor color.Color
	if view.Cursor != nil {
		cursorColor = view.Cursor.Color
	}
	if prev.Cursor != nil {
		prevCursorColor = prev.Cursor.Color
	}
	for _, c := range []struct {
		next, prev color.Color
		reset      string
		set        func(string) string
	}{
		{cursorColor, prevCursorColor, ansi.ResetCursorColor, ansi.SetCursorColor},
		{view.ForegroundColor, prev.ForegroundColor, ansi.ResetForegroundColor, ansi.SetForegroundColor},
		{view.BackgroundColor, prev.BackgroundColor, ansi.ResetBackgroundColor, ansi.SetBackgroundColor},
	} {
		switch {
		case c.next == c.prev:
			continue
		case c.next == nil:
			_, _ = s.scr.WriteString(c.reset)
		default:
			if col, ok := colorful.MakeColor(c.next); ok {
				_, _ = s.scr.WriteString(c.set(col.Hex()))
			}
		}
	}

	var style, prevStyle int
	if cur := view.Cursor; cur != nil {
		style = encodeCursorStyle(cur.Shape, cur.Blink)
	}
	if cur := prev.Cursor; cur != nil {
		prevStyle = encodeCursorStyle(cur.Shape, cur.Blink)
	}
	if style != prevStyle {
		_, _ = s.scr.WriteString(ansi.SetCursorStyle(style))
	}

	before, after := prev.ProgressBar, view.ProgressBar
	if before == nil {
		// There is nothing to clear on the first frame.
		if after != nil && (s.hasLastView || after.State != ProgressBarNone) {
			setProgressBar(s, after)
		}
		return
	}
	if after == nil || *before != *after {
		setProgressBar(s, after)
	}
}

func (s *cursedRenderer) writeFrameLocked(view View, altScreenChanged bool) error {
	s.scr.Render(s.cellbuf.RenderBuffer)
	// Rendering can move the cursor, so set its final position afterward.
	if cur := view.Cursor; cur != nil {
		s.scr.MoveTo(cur.X, cur.Y)
	} else if !view.AltScreen {
		// A hidden inline cursor left at the right edge can cause unwanted wraps.
		if x, y := s.scr.Position(); x >= s.width-1 {
			s.scr.MoveTo(0, y)
		}
	}
	if err := s.scr.Flush(); err != nil {
		return fmt.Errorf("bubbletea: error flushing screen writer: %w", err)
	}

	hasUpdates := s.buf.Len() > 0
	wasVisible := s.hasLastView && s.lastView.Cursor != nil
	visible := view.Cursor != nil
	visibilityChanged := !s.hasLastView || wasVisible != visible || altScreenChanged
	// Synchronized output wraps screen updates, not a lone visibility change.
	// Without it, hide a cursor that stays visible to reduce repaint flicker.
	syncOutput := hasUpdates && s.syncdUpdates
	maskFlicker := hasUpdates && !s.syncdUpdates && wasVisible && visible

	var buf bytes.Buffer
	// Cursor visibility is screen-specific, so switch screens before setting it.
	s.writeAltScreenTransition(&buf, view, altScreenChanged)
	if syncOutput {
		buf.WriteString(ansi.SetModeSynchronizedOutput)
	}
	if maskFlicker || (visibilityChanged && !visible) {
		buf.WriteString(ansi.ResetModeTextCursorEnable)
	}
	if hasUpdates {
		buf.Write(s.buf.Bytes())
	}
	if maskFlicker || (visibilityChanged && visible) {
		buf.WriteString(ansi.SetModeTextCursorEnable)
	}
	if syncOutput {
		buf.WriteString(ansi.ResetModeSynchronizedOutput)
	}
	s.buf.Reset()

	if buf.Len() == 0 {
		return nil
	}
	if s.logger != nil {
		s.logger.Printf("output: %q", buf.String())
	}
	if _, err := io.Copy(s.w, &buf); err != nil {
		return fmt.Errorf("bubbletea: error flushing update to the writer: %w", err)
	}
	return nil
}
