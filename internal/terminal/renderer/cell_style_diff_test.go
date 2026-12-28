package uv

import (
	"image/color"
	"testing"
)

func TestStyleDiffMixedResets(t *testing.T) {
	from := Style{
		Fg:             color.White,
		Bg:             color.Black,
		UnderlineColor: color.White,
		Underline:      UnderlineDouble,
		Attrs:          AttrBold | AttrFaint | AttrBlink | AttrRapidBlink | AttrConceal,
	}

	t.Run("shared resets precede re-enabling surviving attributes", func(t *testing.T) {
		to := Style{
			Underline: UnderlineCurly,
			Attrs:     AttrFaint | AttrRapidBlink | AttrReverse,
		}
		// SGR 22 clears both intensity modes and SGR 25 clears both blink
		// modes, even though the destination retains one mode from each pair.
		const want = "\x1b[39;49;59;22;25;28;2;6;7;4:3m"
		if got := StyleDiff(&from, &to); got != want {
			t.Errorf("StyleDiff() = %q, want %q", got, want)
		}
	})

	t.Run("disabling underline preserves its configured color", func(t *testing.T) {
		to := from
		to.Underline = UnderlineNone
		const want = "\x1b[24m"
		if got := StyleDiff(&from, &to); got != want {
			t.Errorf("StyleDiff() = %q, want %q", got, want)
		}
	})
}

func TestStyleDiffEquivalentColorRepresentations(t *testing.T) {
	// Distinct Go color types can describe the same rendered RGBA value.
	rgba := color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}
	nrgba := color.NRGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}
	from := Style{Fg: rgba, Bg: rgba, UnderlineColor: rgba}
	to := Style{Fg: nrgba, Bg: nrgba, UnderlineColor: nrgba}
	if got := StyleDiff(&from, &to); got != "" {
		t.Errorf("StyleDiff() for equivalent colors = %q, want no SGR", got)
	}

	to.Attrs = AttrItalic
	const want = "\x1b[3m"
	if got := StyleDiff(&from, &to); got != want {
		t.Errorf("StyleDiff() with only italic added = %q, want %q", got, want)
	}
}
