package tea

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestCursedRendererFlushOutputEnvelope(t *testing.T) {
	tests := []struct {
		name       string
		sync       bool
		showBefore bool
		showAfter  bool
		enterAlt   bool
		prefix     string
		suffix     string
	}{
		{
			name: "unsynchronized visible repaint", showBefore: true, showAfter: true,
			prefix: ansi.ResetModeTextCursorEnable, suffix: ansi.SetModeTextCursorEnable,
		},
		{
			name: "synchronized visible repaint", sync: true, showBefore: true, showAfter: true,
			prefix: ansi.SetModeSynchronizedOutput, suffix: ansi.ResetModeSynchronizedOutput,
		},
		{
			name: "synchronized alternate screen with hidden cursor", sync: true, enterAlt: true,
			prefix: ansi.SetModeAltScreenSaveCursor + ansi.SetModeSynchronizedOutput + ansi.ResetModeTextCursorEnable,
			suffix: ansi.ResetModeSynchronizedOutput,
		},
		{
			name: "synchronized alternate screen with visible cursor", sync: true, enterAlt: true, showBefore: true, showAfter: true,
			prefix: ansi.SetModeAltScreenSaveCursor + ansi.SetModeSynchronizedOutput,
			suffix: ansi.SetModeTextCursorEnable + ansi.ResetModeSynchronizedOutput,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 20, 4)
			r.setNoInput(true) // Omit keyboard protocol sequences on the screen switch.
			r.setSyncdUpdates(tt.sync)
			view := NewView("old")
			if tt.showBefore {
				view.Cursor = &Cursor{}
			}
			r.render(view)
			if _, err := r.flush(false); err != nil {
				t.Fatalf("initial flush: %v", err)
			}
			out.Reset()

			view = NewView("new frame")
			view.AltScreen = tt.enterAlt
			if tt.showAfter {
				view.Cursor = &Cursor{}
			}
			r.render(view)
			if active, err := r.flush(false); !active || err != nil {
				t.Fatalf("flush = %v, %v", active, err)
			}
			got := out.String()
			body, prefixOK := strings.CutPrefix(got, tt.prefix)
			body, suffixOK := strings.CutSuffix(body, tt.suffix)
			if !prefixOK || !suffixOK || !strings.Contains(body, view.Content) {
				t.Fatalf("flush = %q, want %q before frame content and %q after it", got, tt.prefix, tt.suffix)
			}
			for _, seq := range []string{ansi.SetModeSynchronizedOutput, ansi.ResetModeSynchronizedOutput, ansi.SetModeTextCursorEnable, ansi.ResetModeTextCursorEnable} {
				if strings.Contains(body, seq) {
					t.Errorf("unexpected envelope sequence %q in frame body %q", seq, body)
				}
			}
		})
	}
}
