package protocol

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	shellProtocolOSC  = "7770"
	NonceSize         = 32
	CommandBytes      = 64 << 10
	PhysicalLineBytes = 512
	CaptureBytes      = 1 << 20
)

type Marker struct {
	Kind      byte
	Nonce     string
	Status    int
	HasStatus bool
	Malformed bool
	Start     int64
	End       int64
}

type Parser struct {
	inOSC       bool
	c1          bool
	escape      bool
	skipCSI     bool
	skipString  bool
	skipEscape  bool
	utf8Remain  int
	startOffset int64
	payload     []byte
}

func (p *Parser) Feed(offset int64, data []byte) []Marker {
	var markers []Marker
	for i, b := range data {
		absolute := offset + int64(i)
		// C1 controls occupy the same byte range as UTF-8 continuation bytes.
		// Track valid multibyte text so Unicode output cannot accidentally open a
		// control string and consume a following protocol marker.
		if p.utf8Remain > 0 {
			if b >= 0x80 && b <= 0xbf {
				p.utf8Remain--
				continue
			}
			p.utf8Remain = 0
		}
		switch {
		case b >= 0xc2 && b <= 0xdf:
			p.utf8Remain = 1
			continue
		case b >= 0xe0 && b <= 0xef:
			p.utf8Remain = 2
			continue
		case b >= 0xf0 && b <= 0xf4:
			p.utf8Remain = 3
			continue
		}
		if p.skipCSI {
			if b >= 0x40 && b <= 0x7e {
				p.skipCSI = false
			}
			continue
		}
		if p.skipString {
			if p.skipEscape {
				p.skipEscape = false
				if b == '\\' {
					p.skipString = false
				}
				continue
			}
			if b == 0x07 || b == 0x9c {
				p.skipString = false
			} else if b == 0x1b {
				p.skipEscape = true
			}
			continue
		}
		if !p.inOSC && p.escape {
			p.escape = false
			switch b {
			case ']':
				p.beginOSC(p.startOffset, false)
			case '[':
				p.skipCSI = true
			case 'P', 'X', '^', '_':
				p.skipString = true
			}
			continue
		}
		if !p.inOSC {
			switch b {
			case 0x9d:
				p.beginOSC(absolute, true)
				continue
			case 0x9b:
				p.skipCSI = true
				continue
			case 0x90, 0x98, 0x9e, 0x9f:
				p.skipString = true
				continue
			}
			if b == 0x1b {
				p.escape = true
				p.startOffset = absolute
			}
			continue
		}
		if b == 0x07 || b == 0x9c {
			if marker, ok := p.finishOSC(absolute + 1); ok {
				markers = append(markers, marker)
			}
			continue
		}
		if p.escape {
			p.escape = false
			if len(p.payload) == 0 && b == ']' {
				p.inOSC = true
				p.c1 = false
				continue
			}
			if b == '\\' {
				if marker, ok := p.finishOSC(absolute + 1); ok {
					markers = append(markers, marker)
				}
				continue
			}
			p.payload = append(p.payload, 0x1b, b)
			continue
		}
		if b == 0x1b {
			p.escape = true
			continue
		}
		if len(p.payload) < 512 {
			p.payload = append(p.payload, b)
		} else {
			// Keep consuming to the terminator, but make a protocol-looking
			// oversized OSC unambiguously malformed.
			p.payload = append(p.payload[:512], 0xff)
		}
	}
	return markers
}

func (p *Parser) beginOSC(offset int64, c1 bool) {
	p.inOSC = true
	p.c1 = c1
	p.escape = false
	p.startOffset = offset
	p.payload = p.payload[:0]
}

func (p *Parser) finishOSC(end int64) (Marker, bool) {
	payload := string(p.payload)
	start := p.startOffset
	p.inOSC = false
	p.escape = false
	p.payload = p.payload[:0]
	parts := strings.Split(payload, ";")
	if len(parts) < 3 || parts[0] != shellProtocolOSC || len(parts[1]) != 1 {
		return Marker{}, false
	}
	marker := Marker{Kind: parts[1][0], Start: start, End: end}
	if marker.Kind != 'P' && marker.Kind != 'B' && marker.Kind != 'E' {
		return Marker{}, false
	}
	marker.Nonce = parts[2]
	if !validNonce(marker.Nonce) {
		marker.Malformed = true
	}
	if marker.Kind == 'E' {
		if len(parts) != 4 {
			marker.Malformed = true
		} else if status, err := strconv.Atoi(parts[3]); err != nil || status < 0 || status > 255 {
			marker.Malformed = true
		} else {
			marker.Status, marker.HasStatus = status, true
		}
	} else if len(parts) != 3 {
		marker.Malformed = true
	}
	return marker, true
}

func NewNonce() (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	var random [NonceSize]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate shell protocol nonce: %w", err)
	}
	out := make([]byte, len(random))
	for i, value := range random {
		out[i] = alphabet[int(value)%len(alphabet)]
	}
	return string(out), nil
}

func validNonce(value string) bool {
	if len(value) != NonceSize {
		return false
	}
	for i := range value {
		b := value[i]
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')) {
			return false
		}
	}
	return true
}

func BuildProbe(nonce string) ([]byte, error) {
	if !validNonce(nonce) {
		return nil, errors.New("invalid shell protocol nonce")
	}
	// A shell with inherited errexit deliberately emits no marker. The eval
	// returns a known non-zero status so enable verifies that foreground eval,
	// status expansion, test, and printf all survive before sharing is enabled.
	return []byte(fmt.Sprintf("case $- in *e*) :;; *) eval ':; (exit 7)'; test \"$(printf '%%d' \"$?\")\" -eq 7 && printf '\\033]7770;P;%%s\\007' '%s';; esac\n", nonce)), nil
}

func BuildCommandPayload(nonce, command string) ([]byte, error) {
	if !validNonce(nonce) {
		return nil, errors.New("invalid shell protocol nonce")
	}
	if strings.IndexByte(command, 0) >= 0 {
		return nil, errors.New("shared shell command contains NUL")
	}
	if len(command) > CommandBytes {
		return nil, fmt.Errorf("shared shell command exceeds %d bytes", CommandBytes)
	}
	chunks := quoteEvalSource(":;\n" + command)
	var out strings.Builder
	fmt.Fprintf(&out, "printf '\\033]7770;P;%%s\\007' '%s'; printf '\\033]7770;B;%%s\\007' '%s'; PAGER=cat; GIT_PAGER=cat; SYSTEMD_PAGER=cat; MANPAGER=cat; GIT_TERMINAL_PROMPT=0; export PAGER GIT_PAGER SYSTEMD_PAGER MANPAGER GIT_TERMINAL_PROMPT; eval ", nonce, nonce)
	for i, chunk := range chunks {
		if i > 0 {
			out.WriteString("\\\n")
		}
		out.WriteString(chunk)
	}
	fmt.Fprintf(&out, "; printf '\\033]7770;E;%%s;%%d\\007' '%s' \"$?\"\n", nonce)
	payload := out.String()
	for _, line := range strings.Split(payload, "\n") {
		if len(line) > PhysicalLineBytes {
			return nil, errors.New("shared shell wrapper exceeds canonical line limit")
		}
		if strings.HasPrefix(line, "~") {
			return nil, errors.New("unsafe SSH escape at start of injected line")
		}
	}
	return []byte(payload), nil
}

func quoteEvalSource(source string) []string {
	const chunkBytes = 48
	chunks := make([]string, 0, (len(source)/chunkBytes)+1)
	for len(source) > 0 {
		n := chunkBytes
		if len(source) < n {
			n = len(source)
		}
		part := source[:n]
		source = source[n:]
		escaped := strings.ReplaceAll(part, "'", "'\"'\"'")
		// A literal newline is valid inside POSIX single quotes, but the next
		// physical PTY line must not begin with user-controlled bytes: OpenSSH
		// recognizes a leading '~' before the remote shell sees it. Close and
		// immediately reopen the quote at every physical line start so each such
		// line begins with a quote while eval reconstructs the exact newline.
		escaped = strings.ReplaceAll(escaped, "\n", "\n''")
		chunks = append(chunks, "'"+escaped+"'")
	}
	if len(chunks) == 0 {
		return []string{"''"}
	}
	return chunks
}

type terminalControl byte

const (
	terminalText terminalControl = iota
	terminalEscape
	terminalCSI
	terminalString
	terminalStringEscape
)

// consume advances past a byte in a terminal control sequence. OSC and other
// control strings have the same terminators for text sanitization.
func (state terminalControl) consume(b byte) terminalControl {
	switch state {
	case terminalEscape:
		switch b {
		case '[':
			return terminalCSI
		case ']', 'P', 'X', '^', '_':
			return terminalString
		default:
			return terminalText
		}
	case terminalCSI:
		if b >= 0x40 && b <= 0x7e {
			return terminalText
		}
	case terminalString:
		switch b {
		case 0x07, 0x9c:
			return terminalText
		case 0x1b:
			return terminalStringEscape
		}
	case terminalStringEscape:
		switch b {
		case '\\':
			return terminalText
		case 0x1b:
			return terminalStringEscape
		default:
			return terminalString
		}
	}
	return state
}

// SanitizeText strips terminal control protocols and models carriage
// returns as line overwrites, producing bounded plain UTF-8 for model context.
func SanitizeText(raw []byte, limit int) (string, bool) {
	var plain bytes.Buffer
	state := terminalText
	line := make([]byte, 0, 256)
	utf8Remain := 0
	for i, b := range raw {
		if state != terminalText {
			state = state.consume(b)
			continue
		}
		// Do not interpret UTF-8 continuation bytes as C1 controls.
		if utf8Remain > 0 {
			if b >= 0x80 && b <= 0xbf {
				line = append(line, b)
				utf8Remain--
				continue
			}
			utf8Remain = 0
		}
		switch b {
		case 0x1b:
			state = terminalEscape
		case 0x9b:
			state = terminalCSI
		case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
			state = terminalString
		case '\r':
			if i+1 == len(raw) || raw[i+1] != '\n' {
				line = line[:0]
			}
		case '\n':
			plain.Write(line)
			plain.WriteByte('\n')
			line = line[:0]
		case '\t':
			line = append(line, b)
		default:
			if b < 0x20 || b == 0x7f {
				continue
			}
			line = append(line, b)
			switch {
			case b >= 0xc2 && b <= 0xdf:
				utf8Remain = 1
			case b >= 0xe0 && b <= 0xef:
				utf8Remain = 2
			case b >= 0xf0 && b <= 0xf4:
				utf8Remain = 3
			}
		}
	}
	plain.Write(line)
	valid := strings.ToValidUTF8(plain.String(), "")
	var cleaned strings.Builder
	cleaned.Grow(len(valid))
	for _, r := range valid {
		if r >= 0x80 && r <= 0x9f {
			continue
		}
		cleaned.WriteRune(r)
	}
	text := cleaned.String()
	if limit <= 0 || len(text) <= limit {
		return text, false
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit], true
}
