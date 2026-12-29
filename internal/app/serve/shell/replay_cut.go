package shell

import (
	"bytes"
	"fmt"
	"slices"
)

const (
	maxCutModes    = 64
	maxCutSequence = 128
)

type privateMode struct {
	number int
	set    bool
}

// replayCut follows output that has left the replay window. Replay that starts
// at the cut would otherwise lose terminal modes such as the alternate screen,
// and print the rest of an escape sequence, often an image upload, as text.
type replayCut struct {
	modes []privateMode
	// pending is the unfinished escape sequence at the cut. A control string
	// keeps only its introducer.
	pending []byte
}

func (c *replayCut) inString() bool {
	return len(c.pending) == 2 && bytes.IndexByte([]byte("_]P^X"), c.pending[1]) >= 0
}

// feed consumes output in stream order.
func (c *replayCut) feed(data []byte) {
	for len(data) > 0 {
		if len(c.pending) == 0 || c.inString() {
			terminators := "\x1b"
			if len(c.pending) > 0 {
				// CAN and SUB cancel a control string.
				terminators = "\x1b\x18\x1a"
				if c.pending[1] == ']' {
					// BEL also ends an operating system command.
					terminators = "\x1b\x18\x1a\x07"
				}
			}
			end := bytes.IndexAny(data, terminators)
			if end < 0 {
				return
			}
			c.pending = c.pending[:0]
			if data[end] == 0x1b {
				c.pending = append(c.pending, 0x1b)
			}
			data = data[end+1:]
			continue
		}
		c.step(data[0])
		data = data[1:]
	}
}

// step advances an escape sequence that is not a control string.
func (c *replayCut) step(b byte) {
	switch {
	case b == 0x1b:
		c.pending = append(c.pending[:0], b)
	case b == 0x18 || b == 0x1a || len(c.pending) >= maxCutSequence:
		c.pending = c.pending[:0]
	case b < 0x20 || b == 0x7f:
		// Other control characters act without ending the sequence.
	case len(c.pending) == 1 && bytes.IndexByte([]byte("[_]P^X"), b) >= 0:
		c.pending = append(c.pending, b)
	case len(c.pending) > 1 && c.pending[1] == '[':
		if b >= 0x40 && b <= 0x7e {
			c.finishCSI(c.pending[2:], b)
			c.pending = c.pending[:0]
			return
		}
		c.pending = append(c.pending, b)
	case b >= 0x20 && b <= 0x2f:
		c.pending = append(c.pending, b)
	default:
		if len(c.pending) == 1 && b == 'c' {
			c.modes = c.modes[:0]
		}
		c.pending = c.pending[:0]
	}
}

func (c *replayCut) finishCSI(params []byte, final byte) {
	if (final != 'h' && final != 'l') || len(params) == 0 || params[0] != '?' {
		return
	}
	for param := range bytes.SplitSeq(params[1:], []byte{';'}) {
		number := 0
		for _, digit := range param {
			if digit < '0' || digit > '9' || number > 9999 {
				number = 0
				break
			}
			number = number*10 + int(digit-'0')
		}
		if number == 0 {
			continue
		}
		c.setMode(privateMode{number: number, set: final == 'h'})
	}
}

func (c *replayCut) setMode(next privateMode) {
	c.modes = slices.DeleteFunc(c.modes, func(mode privateMode) bool {
		// The alternate-screen modes switch the same screen.
		return mode.number == next.number || mode.alternateScreen() && next.alternateScreen()
	})
	if len(c.modes) >= maxCutModes {
		// Drop the oldest mode, but never the one that says which screen is shown.
		oldest := slices.IndexFunc(c.modes, func(mode privateMode) bool { return !mode.alternateScreen() })
		c.modes = slices.Delete(c.modes, oldest, oldest+1)
	}
	c.modes = append(c.modes, next)
}

func (m privateMode) alternateScreen() bool {
	return m.number == 1049 || m.number == 1047 || m.number == 47
}

// prelude returns the bytes that put a reset terminal in the state at the cut.
func (c *replayCut) prelude() []byte {
	var out bytes.Buffer
	for _, mode := range c.modes {
		final := 'l'
		if mode.set {
			final = 'h'
		}
		fmt.Fprintf(&out, "\x1b[?%d%c", mode.number, final)
	}
	out.Write(c.pending)
	if c.inString() {
		// The x makes it a string no terminal acts on, whatever follows.
		out.WriteByte('x')
	}
	return out.Bytes()
}

func (c *replayCut) alternateScreen() bool {
	return slices.ContainsFunc(c.modes, func(mode privateMode) bool {
		return mode.set && mode.alternateScreen()
	})
}

type repainter interface{ Repaint() error }

// RepaintAlternateScreen asks a full-screen program to draw itself again, for a
// terminal whose replay no longer holds all of its screen or images.
func (s *Shell) RepaintAlternateScreen() {
	s.mu.Lock()
	cut := replayCut{modes: slices.Clone(s.cut.modes), pending: slices.Clone(s.cut.pending)}
	cut.feed(s.output[s.outputStart:])
	repaint := cut.alternateScreen() && !s.exited
	s.mu.Unlock()
	if process, ok := s.process.(repainter); ok && repaint {
		_ = process.Repaint()
	}
}
