package tea

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/lucasb-eyer/go-colorful"
)

type cursedRenderer struct {
	w                io.Writer
	buf              bytes.Buffer // updates buffer to be flushed to [w]
	scr              *uv.TerminalRenderer
	cellbuf          uv.ScreenBuffer
	lastView         View
	hasLastView      bool
	env              []string
	term             string // the terminal type $TERM
	width, height    int
	mu               sync.Mutex
	profile          colorprofile.Profile
	logger           uv.Logger
	view             View
	hardTabs         bool // whether to use hard tabs to optimize cursor movements
	backspace        bool // whether to use backspace to optimize cursor movements
	mapnl            bool
	syncdUpdates     bool // whether to use synchronized output mode for updates
	starting         bool // indicates whether the renderer is starting after being stopped
	pendingErase     bool // an scr.Erase() is pending and hasn't been drained by flush yet
	noInput          bool // whether input is disabled, in which case keyboard enhancement queries are pointless
	postFrameMsgs    chan Msg
	lastContentLines []string
	nextContentLines []string
	// lastContentIndependent caches scrollLinesIndependent(lastContentLines).
	// The predicate is a pure per-row property, so the retained frame's verdict
	// is reused instead of rescanning every retained row on every flush.
	lastContentIndependent bool
	forceRedraw            bool
	shuttingDown           atomic.Bool
}

var _ renderer = &cursedRenderer{}

func newCursedRenderer(w io.Writer, env []string, width, height int) (s *cursedRenderer) {
	s = new(cursedRenderer)
	s.w = w
	s.env = env
	s.term = uv.Environ(env).Getenv("TERM")
	s.width, s.height = width, height // This needs to happen before [cursedRenderer.reset].
	s.cellbuf = uv.NewScreenBuffer(s.width, s.height)
	s.postFrameMsgs = make(chan Msg, 2)
	reset(s)
	return
}

// setLogger sets the logger for the renderer.
func (s *cursedRenderer) setLogger(logger uv.Logger) {
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

// setNoInput disables keyboard enhancement requests. When the program runs
// without input, the terminal's response to a keyboard enhancement query
// would arrive after the program has exited and leak into the shell.
func (s *cursedRenderer) setNoInput(noInput bool) {
	s.mu.Lock()
	s.noInput = noInput
	s.mu.Unlock()
}

// resetKeyboardEnhancements writes the sequences that reset keyboard
// enhancement protocols when switching between the main and alt screens.
// modifyOtherKeys has no stack, so it is reset in place; the Kitty keyboard
// stack is popped only if we previously pushed an entry. With input disabled,
// the keyboard protocols are never touched.
func (s *cursedRenderer) resetKeyboardEnhancements(buf *bytes.Buffer) {
	if s.noInput {
		return
	}
	_, _ = buf.WriteString(ansi.ResetModifyOtherKeys)
	if s.hasLastView {
		_, _ = buf.WriteString(ansi.PopKittyKeyboard(1))
	}
}

// setOptimizations sets the cursor movement optimizations.
func (s *cursedRenderer) setOptimizations(hardTabs, backspace, mapnl bool) {
	s.mu.Lock()
	s.hardTabs = hardTabs
	s.backspace = backspace
	s.mapnl = mapnl
	if s.hardTabs {
		s.scr.SetTabStops(s.width)
	} else {
		s.scr.SetTabStops(-1)
	}
	s.scr.SetBackspace(s.backspace)
	s.scr.SetMapNewline(s.mapnl)
	s.mu.Unlock()
}

// start implements renderer.
func (s *cursedRenderer) start() {
	s.shuttingDown.Store(false)
	s.mu.Lock()
	defer s.mu.Unlock()

	// Mark that we're starting. This is used to restore some state when
	// starting the renderer again after it was stopped.
	s.starting = true

	if !s.hasLastView {
		return
	}

	if s.lastView.AltScreen {
		enableAltScreen(s, true, true)
	}
	enableTextCursor(s, s.lastView.Cursor != nil)
	if s.lastView.Cursor != nil {
		if s.lastView.Cursor.Color != nil {
			col, ok := colorful.MakeColor(s.lastView.Cursor.Color)
			if ok {
				_, _ = s.scr.WriteString(ansi.SetCursorColor(col.Hex()))
			}
		}
		curStyle := encodeCursorStyle(s.lastView.Cursor.Shape, s.lastView.Cursor.Blink)
		if curStyle != 0 && curStyle != 1 {
			_, _ = s.scr.WriteString(ansi.SetCursorStyle(curStyle))
		}
	}
	if s.lastView.ForegroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.ForegroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetForegroundColor(col.Hex()))
		}
	}
	if s.lastView.BackgroundColor != nil {
		col, ok := colorful.MakeColor(s.lastView.BackgroundColor)
		if ok {
			_, _ = s.scr.WriteString(ansi.SetBackgroundColor(col.Hex()))
		}
	}
	if !s.lastView.DisableBracketedPasteMode {
		_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
	}
	if s.lastView.ReportFocus {
		_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
	}
	switch s.lastView.MouseMode {
	case MouseModeNone:
	case MouseModeCellMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
	case MouseModeAllMotion:
		_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
	}
	if s.lastView.WindowTitle != "" {
		_, _ = s.scr.WriteString(ansi.SetWindowTitle(s.lastView.WindowTitle))
	}
	if s.lastView.ProgressBar != nil {
		setProgressBar(s, s.lastView.ProgressBar)
	}
	if !s.noInput {
		// Enable modifyOtherKeys and Kitty keyboard protocol.
		// Both can coexist; terminals ignore what they don't support.
		_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)

		kittyFlags := keyboardEnhancementsFlags(s.lastView.KeyboardEnhancements)
		// The entry was popped when the renderer was stopped, so push a fresh
		// one for the screen we're about to restore.
		_, _ = s.scr.WriteString(ansi.PushKittyKeyboard(kittyFlags))
	}
}

// beginShutdown prevents new PostFrame result factories from being admitted.
// A factory already admitted by an in-flight flush may finish, but its message
// is best-effort and Program.Update is never called after shutdown.
func (s *cursedRenderer) beginShutdown() {
	s.shuttingDown.Store(true)
}

// close implements renderer.
func (s *cursedRenderer) close() (err error) {
	s.beginShutdown()
	s.mu.Lock()
	defer s.mu.Unlock()

	// Closing without a final flush (for example, a killed Program) discards the
	// queued side band and its result message. Neither may survive a restart.
	s.view.PostFrame = ""
	s.view.PostFrameMsg = nil

	// Cleanup belongs to the latest submitted View so immediate shutdown also
	// releases resources that reached the terminal before their result message
	// was processed. Write it before alternate-screen and mode restoration.
	if s.view.TerminalCleanup != "" {
		_, _ = s.buf.WriteString(s.view.TerminalCleanup)
	} else if s.hasLastView && s.lastView.TerminalCleanup != "" {
		_, _ = s.buf.WriteString(s.lastView.TerminalCleanup)
	}

	// Exit the altScreen and show cursor before closing. It's important that
	// we don't change the [cursedRenderer] altScreen and cursorHidden states
	// so that we can restore them when we start the renderer again. This is
	// used when the user suspends the program and then resumes it.
	if s.hasLastView { //nolint:nestif
		lv := &s.lastView
		// NOTE: The Kitty keyboard specs specify that the terminal should have
		// two registries for the main and alt screens. We disable keyboard
		// enhancements whenever we enter/exit alt screen mode in
		// [cursedRenderer.flush].
		// Here, we pop the keyboard protocol of the last screen used,
		// assuming the other screen is already popped when we switched screens.
		// With input disabled we never pushed an entry, so there is nothing to pop.
		//
		// The reset is written straight to [cursedRenderer.buf], but bytes
		// queued by an earlier start() may still be pending inside the screen
		// renderer. Drain them first: a stop that never reaches a flush (for
		// example a killed program) would otherwise emit the Kitty pop ahead of
		// the push it belongs to, leaving that entry orphaned on the terminal.
		_ = s.scr.Flush() // drain the pending push so the pop below follows it
		s.resetKeyboardEnhancements(&s.buf)

		// Go to the bottom of the screen.
		// We need to go to the bottom of the screen regardless of whether
		// we're in alt screen mode or not to avoid leaving the cursor in the
		// middle in terminals that don't support alt screen mode.
		s.scr.MoveTo(0, s.cellbuf.Height()-1)
		_ = s.scr.Flush() // we need to flush to write the cursor movement
		if lv.AltScreen {
			enableAltScreen(s, false, true)
		} else {
			_, _ = s.scr.WriteString(ansi.EraseScreenBelow)
		}
		if lv.Cursor == nil {
			enableTextCursor(s, true)
		}
		if !lv.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
		if lv.ReportFocus {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
		switch lv.MouseMode {
		case MouseModeNone:
		case MouseModeCellMotion, MouseModeAllMotion:
			_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
				ansi.ResetModeMouseAnyEvent +
				ansi.ResetModeMouseExtSgr)
		}

		if lv.WindowTitle != "" {
			// Clear the window title if it was set.
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(""))
		}
		if lc := lv.Cursor; lc != nil {
			curShape := encodeCursorStyle(lc.Shape, lc.Blink)
			if curShape != 0 && curShape != 1 {
				// Reset the cursor style to default if it was set to something other
				// blinking block.
				_, _ = s.scr.WriteString(ansi.SetCursorStyle(0))
			}

			if lc.Color != nil {
				_, _ = s.scr.WriteString(ansi.ResetCursorColor)
			}
		}

		if lv.BackgroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetBackgroundColor)
		}
		if lv.ForegroundColor != nil {
			_, _ = s.scr.WriteString(ansi.ResetForegroundColor)
		}
		if lv.ProgressBar != nil && lv.ProgressBar.State != ProgressBarNone {
			_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		}
	}

	if s.cellbuf.Method == ansi.GraphemeWidth {
		// Make sure to turn off Unicode mode (2027)
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}

	if err := s.scr.Flush(); err != nil {
		return fmt.Errorf("bubbletea: error closing screen writer: %w", err)
	}

	if s.buf.Len() > 0 {
		if s.logger != nil {
			s.logger.Printf("output: %q", s.buf.String())
		}
		if _, err := io.Copy(s.w, &s.buf); err != nil {
			return fmt.Errorf("bubbletea: error writing to screen: %w", err)
		}
		s.buf.Reset()
	}

	x, y := s.scr.Position()

	// We want to clear the renderer state but not the cursor position. This is
	// because we might be putting the tea process in the background, run some
	// other process, and then return to the tea process. We want to keep the
	// cursor position so that we can continue where we left off.
	reset(s)
	s.scr.SetPosition(x, y)

	return nil
}

// writeString implements renderer.
func (s *cursedRenderer) writeString(str string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.scr.WriteString(str) //nolint:wrapcheck
}

func (s *cursedRenderer) updateTerminalModesLocked(view View, closing bool) (shouldUpdateAltScreen bool) {
	// Alt screen mode.
	shouldUpdateAltScreen = (!s.hasLastView && view.AltScreen) || (s.hasLastView && s.lastView.AltScreen != view.AltScreen)
	if shouldUpdateAltScreen {
		// We want to enter/exit altscreen mode but defer writing the actual
		// sequences until we flush the rest of the updates. This is because we
		// control the cursor visibility and we need to ensure that happens
		// after entering/exiting alt screen mode. Some terminals have
		// different cursor visibility states for main and alt screen modes and
		// this ensures we handle that correctly.
		enableAltScreen(s, view.AltScreen, false)
	}

	// bracketed paste mode.
	if !s.hasLastView || view.DisableBracketedPasteMode != s.lastView.DisableBracketedPasteMode {
		if !view.DisableBracketedPasteMode {
			_, _ = s.scr.WriteString(ansi.SetModeBracketedPaste)
		} else if s.hasLastView {
			_, _ = s.scr.WriteString(ansi.ResetModeBracketedPaste)
		}
	}

	// report focus events mode.
	if !s.hasLastView || s.lastView.ReportFocus != view.ReportFocus {
		if view.ReportFocus {
			_, _ = s.scr.WriteString(ansi.SetModeFocusEvent)
		} else if s.hasLastView {
			_, _ = s.scr.WriteString(ansi.ResetModeFocusEvent)
		}
	}

	// mouse events mode.
	if !s.hasLastView || view.MouseMode != s.lastView.MouseMode {
		switch view.MouseMode {
		case MouseModeNone:
			if s.hasLastView && s.lastView.MouseMode != MouseModeNone {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent +
					ansi.ResetModeMouseAnyEvent +
					ansi.ResetModeMouseExtSgr)
			}
		case MouseModeCellMotion:
			if s.hasLastView && s.lastView.MouseMode == MouseModeAllMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseAnyEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseButtonEvent + ansi.SetModeMouseExtSgr)
		case MouseModeAllMotion:
			if s.hasLastView && s.lastView.MouseMode == MouseModeCellMotion {
				_, _ = s.scr.WriteString(ansi.ResetModeMouseButtonEvent)
			}
			_, _ = s.scr.WriteString(ansi.SetModeMouseAnyEvent + ansi.SetModeMouseExtSgr)
		}
	}

	// Set window title.
	if !s.hasLastView || view.WindowTitle != s.lastView.WindowTitle {
		if s.hasLastView || view.WindowTitle != "" {
			_, _ = s.scr.WriteString(ansi.SetWindowTitle(view.WindowTitle))
		}
	}

	// kitty keyboard protocol.
	s.updateKeyboardEnhancementsLocked(view, closing)
	return shouldUpdateAltScreen
}

// updateKeyboardEnhancementsLocked enables modifyOtherKeys and the Kitty keyboard
// protocol, and resets them when the main/alt screen registry changes. Skipped
// entirely when input is disabled: the enhancements only affect keyboard input,
// and querying the terminal would leave its response unconsumed, leaking into the
// shell after the program exits.
func (s *cursedRenderer) updateKeyboardEnhancementsLocked(view View, closing bool) {
	if s.noInput {
		return
	}
	if s.hasLastView && view.KeyboardEnhancements == s.lastView.KeyboardEnhancements &&
		view.AltScreen == s.lastView.AltScreen {
		return
	}
	// NOTE: We need to reset the keyboard protocol when switching between
	// main and alt screen. This is because the specs specify two different
	// states for the main and alt screen.
	_, _ = s.scr.WriteString(ansi.SetModifyOtherKeys2)

	kittyFlags := keyboardEnhancementsFlags(view.KeyboardEnhancements)
	if !s.hasLastView || view.AltScreen != s.lastView.AltScreen {
		// First render or screen switch: the previous screen's entry (if any)
		// is popped below, so push a fresh one for this screen.
		_, _ = s.scr.WriteString(ansi.PushKittyKeyboard(kittyFlags))
	} else {
		// Only the flags changed while the same screen stays active. Update
		// the topmost stack entry in place instead of churning the stack.
		_, _ = s.scr.WriteString(ansi.KittyKeyboard(kittyFlags, 1))
	}
	if !closing {
		// Request keyboard enhancements when they change
		_, _ = s.scr.WriteString(ansi.RequestKittyKeyboard)
	}
}

// writeAltScreenTransition writes the sequences that switch between the main and
// alternate screens, including the keyboard-enhancement reset both screen
// registries need.
func (s *cursedRenderer) writeAltScreenTransition(buf *bytes.Buffer, view View, shouldUpdate bool) {
	if !shouldUpdate {
		return
	}
	// We always reset keyboard enhancements when switching screens because
	// the terminal is expected to have separate main and alt screen registries.
	s.resetKeyboardEnhancements(buf)
	if view.AltScreen {
		// Entering alt screen mode.
		buf.WriteString(ansi.SetModeAltScreenSaveCursor)
		return
	}
	// Exiting alt screen mode.
	buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
}

// flush implements renderer.
func (s *cursedRenderer) flush(closing bool) (active bool, err error) {
	s.mu.Lock()
	var postFrameErr error
	var postFrameMsg func(error) Msg
	defer func() {
		switch {
		case err != nil:
			// Side-band bytes belong to this exact frame and cannot be retried.
			// A failed frame write may also have advanced retained render state.
			s.view.PostFrame = ""
			s.view.PostFrameMsg = nil
			s.invalidateIncrementalLocked()
		case postFrameErr != nil:
			// A partial side-band write can disturb terminal state independently
			// of the text cells. Repaint before another payload.
			s.invalidateIncrementalLocked()
		}
		s.mu.Unlock()
		if postFrameMsg == nil || closing || s.shuttingDown.Load() {
			return
		}
		msg := postFrameMsg(postFrameErr)
		if msg == nil {
			return
		}
		// Drop the newest acknowledgement if Update cannot drain the queue.
		// The renderer and shutdown path must never wait on result delivery.
		select {
		case s.postFrameMsgs <- msg:
		default:
		}
	}()

	view := s.view
	// Equal inline content keeps its retained height unless the width changes.
	// Alt-screen views also require the retained full terminal height.
	unchangedGeometry := s.cellbuf.Width() == s.width && (!view.AltScreen || s.cellbuf.Height() == s.height)
	repaint := s.forceRedraw || s.starting || s.pendingErase || closing || !s.hasLastView ||
		!viewEquals(&s.lastView, &view) || !unchangedGeometry

	var lines []string
	var independent bool
	if repaint {
		lines, independent = s.drawFrameLocked(&view)
		altScreenChanged := s.updateTerminalModesLocked(view, closing)
		s.updateFrameAppearanceLocked(&view)
		if err := s.writeFrameLocked(view, altScreenChanged); err != nil {
			return true, err
		}
	}

	// Accept the exact view even if no repaint was needed. Commit bookkeeping
	// before its side-band write so a payload error cannot roll back the view.
	postFrame, msg := s.takePostFrameLocked(&view)
	s.lastView = view
	s.hasLastView = true
	if repaint {
		s.forceRedraw = false
		s.nextContentLines = s.lastContentLines[:0]
		s.lastContentLines = lines
		s.lastContentIndependent = independent
	}
	postFrameErr = s.writePostFrame(postFrame)
	postFrameMsg = msg
	return repaint || len(postFrame) > 0 || msg != nil, nil
}

// render implements renderer.
func (s *cursedRenderer) render(v View) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.view = v
}

// messages implements renderer. Delivery is bounded and best-effort: a full
// queue drops the newest acknowledgement rather than blocking rendering. Owners
// must retain unacknowledged state until a later result arrives.
func (s *cursedRenderer) messages() <-chan Msg { return s.postFrameMsgs }

// invalidate forces the next View through a complete repaint. It is used after
// any shared output-writer failure because the terminal may have consumed an
// unknown prefix while the retained render state already advanced.
func (s *cursedRenderer) invalidate() {
	s.mu.Lock()
	s.invalidateIncrementalLocked()
	s.mu.Unlock()
}

func (s *cursedRenderer) invalidateIncrementalLocked() {
	s.forceRedraw = true
	s.nextContentLines = s.lastContentLines[:0]
	s.lastContentLines = nil
	s.lastContentIndependent = true
	s.scr.Erase()
}

// reset implements renderer.
func (s *cursedRenderer) reset() {
	s.mu.Lock()
	reset(s)
	s.mu.Unlock()
}

func reset(s *cursedRenderer) {
	s.buf.Reset()
	s.forceRedraw = false
	s.lastContentLines = nil
	s.nextContentLines = nil
	s.lastContentIndependent = true
	scr := uv.NewTerminalRenderer(&s.buf, s.env)
	scr.SetColorProfile(s.profile)
	scr.SetRelativeCursor(true) // Always start in inline mode
	scr.SetFullscreen(false)    // Always start in inline mode
	if s.hardTabs {
		scr.SetTabStops(s.width)
	} else {
		scr.SetTabStops(-1)
	}
	scr.SetBackspace(s.backspace)
	scr.SetMapNewline(s.mapnl)
	scr.SetScrollOptim(runtime.GOOS != "windows") // disable scroll optimization on Windows due to bugs in some terminals
	s.scr = scr
}

// setColorProfile implements renderer.
func (s *cursedRenderer) setColorProfile(p colorprofile.Profile) {
	s.mu.Lock()
	s.profile = p
	s.scr.SetColorProfile(p)
	s.mu.Unlock()
}

// resize implements renderer.
func (s *cursedRenderer) resize(w, h int) {
	s.mu.Lock()
	// We need to mark the screen for clear to force a redraw. However, we
	// only do so if we're using alt screen or the width has changed.
	// That's because redrawing is expensive and we can avoid it if the
	// width hasn't changed in inline mode. On the other hand, when using
	// alt screen mode, we always want to redraw because some terminals
	// would scroll the screen and our content would be lost.
	s.scr.Erase()
	s.width, s.height = w, h
	s.scr.Resize(s.width, s.height)
	s.pendingErase = true
	s.mu.Unlock()
}

// clearScreen implements renderer.
func (s *cursedRenderer) clearScreen() {
	s.mu.Lock()
	// Move the cursor to the top left corner of the screen and trigger a full
	// screen redraw.
	s.scr.MoveTo(0, 0)
	s.scr.Erase()
	s.pendingErase = true
	s.mu.Unlock()
}

// enableAltScreen sets the alt screen mode.
// Note that this writes to the buffer directly if write is true.
func enableAltScreen(s *cursedRenderer, enable bool, write bool) {
	if enable {
		enterAltScreen(s, write)
	} else {
		exitAltScreen(s, write)
	}
}

func enterAltScreen(s *cursedRenderer, write bool) {
	s.scr.SaveCursor()
	if write {
		s.buf.WriteString(ansi.SetModeAltScreenSaveCursor)
	}
	s.scr.SetFullscreen(true)
	s.scr.SetRelativeCursor(false)
	s.scr.Erase()
}

func exitAltScreen(s *cursedRenderer, write bool) {
	s.scr.Erase()
	s.scr.SetRelativeCursor(true)
	s.scr.SetFullscreen(false)
	if write {
		s.buf.WriteString(ansi.ResetModeAltScreenSaveCursor)
	}
	s.scr.RestoreCursor()
}

// enableTextCursor sets the text cursor mode.
func enableTextCursor(s *cursedRenderer, enable bool) {
	if enable {
		_, _ = s.scr.WriteString(ansi.SetModeTextCursorEnable)
	} else {
		_, _ = s.scr.WriteString(ansi.ResetModeTextCursorEnable)
	}
}

// setSyncdUpdates implements renderer.
func (s *cursedRenderer) setSyncdUpdates(syncd bool) {
	s.mu.Lock()
	s.syncdUpdates = syncd
	s.mu.Unlock()
}

// setWidthMethod implements renderer.
func (s *cursedRenderer) setWidthMethod(method ansi.Method) {
	s.mu.Lock()
	if method == ansi.GraphemeWidth {
		// Turn on Unicode mode (2027) for accurate grapheme width calculation.
		// This is needed for proper rendering of wide characters and emojis.
		_, _ = s.scr.WriteString(ansi.SetModeUnicodeCore)
	} else if s.cellbuf.Method == ansi.GraphemeWidth {
		// Turn off Unicode mode if we're switching away from grapheme width
		// calculation to avoid issues with some terminals that might still be
		// in Unicode mode and render characters incorrectly.
		_, _ = s.scr.WriteString(ansi.ResetModeUnicodeCore)
	}
	s.cellbuf.Method = method
	s.mu.Unlock()
}

// insertAbove implements renderer.
func (s *cursedRenderer) insertAbove(str string) error {
	if len(str) == 0 {
		return nil
	}

	// render queues the latest View for the frame ticker. Flush that queued View
	// before deriving scrollback geometry so cellbuf, cursor position, and the
	// physical terminal all describe the same frame. This also fixes Println from
	// Init: the first View is resized to its actual inline height before insertion.
	if _, err := s.flush(false); err != nil {
		return fmt.Errorf("bubbletea: error flushing before insert above: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Unmanaged scrollback has no meaning in the alternate screen and shifting
	// it would desynchronize the physical terminal from the retained buffers.
	// This also preserves the long-standing Println/Printf contract.
	if s.scr.Fullscreen() {
		return nil
	}

	var sb strings.Builder
	w, h := s.cellbuf.Width(), s.cellbuf.Height()
	_, y := s.scr.Position()

	// We need to scroll the screen up by the number of lines in the queue.
	sb.WriteByte('\r')
	down := h - y - 1
	if down > 0 {
		sb.WriteString(ansi.CursorDown(down))
	}

	lines := strings.Split(str, "\n")
	offset := len(lines)
	for _, line := range lines {
		lineWidth := ansi.StringWidth(line)
		if w > 0 && lineWidth > w {
			offset += (lineWidth - 1) / w
		}
	}

	// Scroll the screen up by the offset to make room for the new lines.
	sb.WriteString(strings.Repeat("\n", offset))

	// XXX: Now go to the top of the screen, insert new lines, and write
	// the queued strings. It is important to use [Screen.moveCursor]
	// instead of [Screen.move] because we don't want to perform any checks
	// on the cursor position.
	up := offset + h - 1
	sb.WriteString(ansi.CursorUp(up))
	sb.WriteString(ansi.InsertLine(offset))
	for _, line := range lines {
		sb.WriteString(line)
		sb.WriteString(ansi.EraseLineRight)
		sb.WriteString("\r\n")
	}

	s.scr.SetPosition(0, 0)

	if s.logger != nil {
		s.logger.Printf("insert above: %q", sb.String())
	}

	n, err := io.WriteString(s.w, sb.String())
	if err != nil {
		s.invalidateIncrementalLocked()
		return fmt.Errorf("bubbletea: error writing insert above to the writer: %w", err)
	}
	if n != sb.Len() {
		s.invalidateIncrementalLocked()
		return fmt.Errorf("bubbletea: error writing insert above to the writer: %w", io.ErrShortWrite)
	}

	return nil
}

// onMouse implements renderer.
func (s *cursedRenderer) onMouse(m MouseMsg) Cmd {
	s.mu.Lock()
	var onMouse func(MouseMsg) Cmd
	if s.hasLastView {
		onMouse = s.lastView.OnMouse
	}
	s.mu.Unlock()
	if onMouse != nil {
		return onMouse(m)
	}
	return nil
}

func setProgressBar(s *cursedRenderer, pb *ProgressBar) {
	if pb == nil {
		_, _ = s.scr.WriteString(ansi.ResetProgressBar)
		return
	}

	var seq string
	switch pb.State {
	case ProgressBarNone:
		seq = ansi.ResetProgressBar
	case ProgressBarDefault:
		seq = ansi.SetProgressBar(pb.Value)
	case ProgressBarError:
		seq = ansi.SetErrorProgressBar(pb.Value)
	case ProgressBarIndeterminate:
		seq = ansi.SetIndeterminateProgressBar
	case ProgressBarWarning:
		seq = ansi.SetWarningProgressBar(pb.Value)
	}
	if seq != "" {
		_, _ = s.scr.WriteString(seq)
	}
}

func viewEquals(a, b *View) bool {
	if a == nil || b == nil {
		return false
	}

	if a.Content != b.Content ||
		a.AltScreen != b.AltScreen ||
		a.DisableBracketedPasteMode != b.DisableBracketedPasteMode ||
		a.ReportFocus != b.ReportFocus ||
		a.MouseMode != b.MouseMode ||
		a.WindowTitle != b.WindowTitle ||
		a.ForegroundColor != b.ForegroundColor ||
		a.BackgroundColor != b.BackgroundColor ||
		a.KeyboardEnhancements != b.KeyboardEnhancements {
		return false
	}

	if (a.Cursor == nil) != (b.Cursor == nil) {
		return false
	}
	if a.Cursor != nil && b.Cursor != nil {
		if a.Cursor.X != b.Cursor.X ||
			a.Cursor.Y != b.Cursor.Y ||
			a.Cursor.Shape != b.Cursor.Shape ||
			a.Cursor.Blink != b.Cursor.Blink ||
			a.Cursor.Color != b.Cursor.Color {
			return false
		}
	}

	if (a.ProgressBar == nil) != (b.ProgressBar == nil) {
		return false
	}
	if a.ProgressBar != nil && b.ProgressBar != nil {
		if *a.ProgressBar != *b.ProgressBar {
			return false
		}
	}

	return true
}

func keyboardEnhancementsFlags(ke KeyboardEnhancements) int {
	flags := 1 // always enable basic key disambiguation
	if ke.ReportEventTypes {
		flags |= ansi.KittyReportEventTypes
	}
	if ke.ReportAlternateKeys {
		flags |= ansi.KittyReportAlternateKeys
	}
	if ke.ReportAllKeysAsEscapeCodes {
		flags |= ansi.KittyReportAllKeysAsEscapeCodes
	}
	if ke.ReportAssociatedText {
		flags |= ansi.KittyReportAssociatedKeys
	}
	return flags
}
