package uv

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTransformLinePreservesEraseAndShift(t *testing.T) {
	for _, tc := range []struct {
		name, oldText, newText, wantOutput string
		caps                               capabilities
	}{
		{"erase prefix", "XXXXXXXX", "     XXX", ansi.EraseLineLeft, noCaps},
		{"erase entire row", "XXXXXXXX", "", ansi.EraseLineRight, noCaps},
		{"insert before suffix using IRM", "abcdefgh", "Xabcdefgh", "X" + ansi.SetModeInsertReplace + "a" + ansi.ResetModeInsertReplace, noCaps},
		{"repaint suffix with ICH available", "abcdefgh", "Xabcdefgh", "Xabcdefgh", capICH},
		{"delete before suffix", "Xabcdefgh", "abcdefgh", "a" + ansi.DeleteCharacter(1), noCaps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewTerminalRenderer(io.Discard, []string{"TERM=dumb"})
			r.caps = tc.caps
			r.SetPosition(0, 0)
			prev := NewScreenBuffer(12, 1)
			NewStyledString(tc.oldText).Draw(prev, prev.Bounds())
			r.curbuf = prev.RenderBuffer
			next := NewScreenBuffer(12, 1)
			NewStyledString(tc.newText).Draw(next, next.Bounds())

			r.transformLine(next.RenderBuffer, 0)
			if got := r.buf.String(); !strings.HasSuffix(got, tc.wantOutput) {
				t.Fatalf("output = %q, want suffix %q", got, tc.wantOutput)
			}
			if got, want := r.curbuf.Line(0), next.Line(0); !slices.Equal(got, want) {
				t.Fatalf("retained row = %q, want %q", got, want)
			}

			r.buf.Reset()
			r.transformLine(next.RenderBuffer, 0)
			if got := r.buf.String(); got != "" {
				t.Fatalf("unchanged row emitted %q", got)
			}
		})
	}
}
