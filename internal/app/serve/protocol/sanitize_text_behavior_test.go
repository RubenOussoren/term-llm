package protocol_test

import (
	"testing"

	"github.com/term-llm/term-llm/internal/app/serve/protocol"
)

func TestSanitizeTextBehavior(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		raw       string
		limit     int
		want      string
		truncated bool
	}{
		// CRLF commits a line; a bare CR overwrites it even if the next
		// byte begins a control sequence rather than printable text.
		{name: "CRLF preserves line", raw: "done\r\nnext\titem", want: "done\nnext\titem"},
		{name: "control between CR and LF", raw: "done\nold\r\x1b[K\n", want: "done\n\n"},
		{name: "trailing CR drops only current line", raw: "done\nold\r", want: "done\n"},

		// Control payloads must not leak printable text or affect lines.
		{name: "DCS with ESC terminator", raw: "before\x1bPpayload\r\nmore\x1b\\after", want: "beforeafter"},
		{name: "raw C1 controls", raw: "a\x9b31mb\x9dpayload\x9cc", want: "abc"},
		{name: "unterminated OSC", raw: "before\x1b]payload\nmore\x1b", want: "before"},
		{name: "incomplete CSI", raw: "before\x1b[?20", want: "before"},

		// These letters and emoji include bytes that would introduce or
		// terminate controls outside UTF-8. The encoded C1 rune is removed.
		{name: "Unicode adjacent to encoded C1", raw: "ěĝ🧜\u009bnext", want: "ěĝ🧜next"},
		{name: "broken UTF-8 before escape", raw: "a\xe2\x1b[31mb", want: "ab"},

		// Count bytes of the final text, not bytes consumed from the PTY.
		{name: "cleanup leaves exact fit", raw: "long obsolete line\r\x1b[2Ké\xff\u009cx", limit: 3, want: "éx"},
		{name: "partial rune at byte limit", raw: "a🧜b", limit: 4, want: "a", truncated: true},
		{name: "no whole rune fits", raw: "é", limit: 1, want: "", truncated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, truncated := protocol.SanitizeText([]byte(tc.raw), tc.limit)
			if got != tc.want || truncated != tc.truncated {
				t.Errorf("SanitizeText(%q, %d) = (%q, %t), want (%q, %t)", tc.raw, tc.limit, got, truncated, tc.want, tc.truncated)
			}
		})
	}
}
